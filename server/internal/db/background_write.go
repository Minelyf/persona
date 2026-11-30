package db

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// BackgroundWriteTimeout covers the observed 37-second checkpoint stalls plus time to recover.
const BackgroundWriteTimeout = 45 * time.Second

const (
	backgroundWriteAttempt = 20 * time.Second
	backgroundWriteBackoff = 200 * time.Millisecond
	backgroundWriteTries   = 3
)

// RetryBackgroundWrite retries a write whose effects can safely be repeated, including after a lost commit reply.
func RetryBackgroundWrite(ctx context.Context, write func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, BackgroundWriteTimeout)
	defer cancel()
	return retryWrite(ctx, func() (error, bool) {
		attempt, cancel := context.WithTimeout(ctx, backgroundWriteAttempt)
		defer cancel()
		err := write(attempt)
		return err, IsTransientWriteError(err)
	})
}

// IsTransientWriteError reports failures that a replayable write can recover from.
// A connection error or client deadline does not tell whether a sent statement committed.
func IsTransientWriteError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if pgconn.SafeToRetry(err) || pgconn.Timeout(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "08000", "08001", "08003", "08006", "08007", "40001", "40P01", "57014", "57P01", "57P02", "57P03":
			return true
		}
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout() ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE)
}

// execNonReplayableWrite can retry pool acquisition separately from execution. Once the statement is sent,
// give it the caller's remaining budget and return any failure with an unknown outcome.
func (d *DB) execNonReplayableWrite(ctx context.Context, sql string, args ...any) error {
	return retryWrite(ctx, func() (error, bool) {
		acquire, cancel := context.WithTimeout(ctx, backgroundWriteAttempt)
		conn, err := d.pool.Acquire(acquire)
		cancel()
		if err != nil {
			return err, IsTransientWriteError(err)
		}
		defer conn.Release()
		_, err = conn.Exec(ctx, sql, args...)
		return err, pgconn.SafeToRetry(err)
	})
}

func retryWrite(ctx context.Context, write func() (error, bool)) error {
	var err error
	for attempt := range backgroundWriteTries {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * backgroundWriteBackoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var retry bool
		err, retry = write()
		if err == nil || !retry {
			return err
		}
	}
	return err
}
