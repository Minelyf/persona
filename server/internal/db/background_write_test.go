package db

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBackgroundWriteRetryIsBounded(t *testing.T) {
	invalid := errors.New("invalid write")
	for _, tc := range []struct {
		name  string
		fail  func(context.Context) error
		want  error
		tries int
	}{
		{name: "reset", fail: func(context.Context) error { return syscall.ECONNRESET }, want: syscall.ECONNRESET, tries: 3},
		{name: "deadline", fail: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, want: context.DeadlineExceeded, tries: 3},
		{name: "permanent", fail: func(context.Context) error { return invalid }, want: invalid, tries: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				attempts := 0
				err := RetryBackgroundWrite(t.Context(), func(ctx context.Context) error {
					attempts++
					return tc.fail(ctx)
				})
				if !errors.Is(err, tc.want) || attempts != tc.tries || time.Since(start) > BackgroundWriteTimeout {
					t.Fatalf("%d writes in %s returned %v, want %d and %v within %s", attempts, time.Since(start), err, tc.tries, tc.want, BackgroundWriteTimeout)
				}
			})
		})
	}
}

func TestBackgroundWriteRetryCancelsDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempts := 0
		done := make(chan error, 1)
		go func() {
			done <- RetryBackgroundWrite(ctx, func(context.Context) error {
				attempts++
				return syscall.ECONNRESET
			})
		}()
		synctest.Wait()
		start := time.Now()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || attempts != 1 || time.Since(start) != 0 {
			t.Fatalf("canceled backoff returned %v after %s and %d attempts", err, time.Since(start), attempts)
		}
	})
}

func TestNonReplayableWritesRetryDialButDoNotResendSQL(t *testing.T) {
	writes := map[string]func(*DB, context.Context) error{
		"model call": func(d *DB, ctx context.Context) error {
			return d.AddModelCall(ctx, time.Now(), ModelCall{Purpose: "test", InputTokens: 11})
		},
		"work event": func(d *DB, ctx context.Context) error {
			return d.AddWorkEvent(ctx, WorkEvent{At: time.Now(), MachineID: "box", SessionID: "one", Kind: "answered"})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			for _, receipt := range []string{"received", "lost"} {
				t.Run(receipt, func(t *testing.T) {
					var applied atomic.Int32
					d := openWriteTestDB(t, true, func(backend *pgproto3.Backend) {
						if readWriteTestQuery(backend) == "" {
							return
						}
						applied.Add(1)
						if receipt == "received" {
							backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("INSERT 0 1")})
							backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
							if backend.Flush() == nil {
								_, _ = backend.Receive()
							}
						}
					})
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					if err := write(d, ctx); (err == nil) != (receipt == "received") || applied.Load() != 1 {
						t.Fatalf("applied %d times with receipt %s, write returned %v", applied.Load(), receipt, err)
					}
				})
			}
		})
	}
}

func TestMetricsBatchLeavesUnconfirmedCommitToCaller(t *testing.T) {
	var begins, commits atomic.Int32
	d := openWriteTestDB(t, false, func(backend *pgproto3.Backend) {
		for query := readWriteTestQuery(backend); query != ""; query = readWriteTestQuery(backend) {
			switch strings.ToLower(query) {
			case "begin":
				if begins.Add(1) != 1 {
					return
				}
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("BEGIN")})
			case "commit":
				commits.Add(1)
				return
			default:
				if !strings.HasPrefix(query, "INSERT INTO machine_metrics ") {
					return
				}
				for range 2 {
					backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("INSERT 0 1")})
				}
			}
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'T'})
			if backend.Flush() != nil {
				return
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := d.InsertMetrics(ctx, []MachineSample{{Machine: "one"}, {Machine: "two"}}); !IsTransientWriteError(err) ||
		begins.Load() != 1 || commits.Load() != 1 {
		t.Fatalf("batch returned %v after %d begins and %d commits", err, begins.Load(), commits.Load())
	}
}

// Exercise the real pgx wire path without a listener, and control when it sees the commit reply.
func openWriteTestDB(t *testing.T, resetFirstDial bool, serve func(*pgproto3.Backend)) *DB {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("postgres://test@127.0.0.1/persona?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	var dials atomic.Int32
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		if resetFirstDial && dials.Add(1) == 1 {
			return nil, syscall.ECONNRESET
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			backend := pgproto3.NewBackend(server, server)
			msg, err := backend.ReceiveStartupMessage()
			if _, ok := msg.(*pgproto3.StartupMessage); err != nil || !ok {
				return // pgx can send a cancel request after losing a reply
			}
			backend.Send(&pgproto3.AuthenticationOk{})
			backend.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
			backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if backend.Flush() == nil {
				serve(backend)
			}
		}()
		return client, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &DB{pool: pool}
}

func readWriteTestQuery(backend *pgproto3.Backend) string {
	msg, err := backend.Receive()
	if query, ok := msg.(*pgproto3.Query); err == nil && ok {
		return query.String
	}
	return ""
}
