package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestLauncherModelsWaitForReconnectCatalog(t *testing.T) {
	for _, catalogMethod := range []string{"launchers.catalog", "launchers.managed"} {
		t.Run(catalogMethod, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const machine, launcher = "box", "managed-test"
				d := newTestDevices(t)
				connected := make(chan struct{}, 2)
				d.opts.OnConnected = func(string) { connected <- struct{}{} }
				d.opts.NodeCalls = func(context.Context, string) []devicewire.NodeCall {
					params := json.RawMessage(`{"launchers":[{"name":"managed-test"}]}`)
					return []devicewire.NodeCall{{Method: "launchers.catalog", Params: params,
						Fallback: &devicewire.NodeCall{Method: "launchers.managed", Params: params}}}
				}
				applying, apply := make(chan struct{}), make(chan struct{})
				listing, list := make(chan struct{}), make(chan struct{})
				allowApply := sync.OnceFunc(func() { close(apply) })
				allowList := sync.OnceFunc(func() { close(list) })
				defer allowApply()
				defer allowList()
				var dials atomic.Int32
				first := &testNode{}
				m := newMachine(d, MachineConfig{ID: machine, Kind: "ssh"})
				m.dialNode = func(ctx context.Context) (net.Conn, error) {
					if dials.Add(1) == 1 {
						return first.dial(ctx)
					}
					a, b := net.Pipe()
					peer := rpc.New("n", b)
					var applied atomic.Bool
					peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
						switch method {
						case "node.info":
							return proto.NodeInfo{Version: "test"}, nil
						case catalogMethod:
							close(applying)
							<-apply
							applied.Store(true)
						case "launchers.catalog":
							return nil, errors.New("unknown method launchers.catalog")
						case "sessions.list":
							close(listing)
							<-list
							return map[string]any{"sessions": []proto.Session{}}, nil
						case "launchers.models":
							var in struct{ Name string }
							if err := json.Unmarshal(params, &in); err != nil {
								return nil, err
							}
							if in.Name != launcher || !applied.Load() {
								return nil, fmt.Errorf("unknown launcher %q", in.Name)
							}
							return proto.LauncherModels{Agent: "claude"}, nil
						}
						return map[string]bool{"ok": true}, nil
					}
					go func() { _ = peer.Serve(ctx, b); _ = b.Close() }()
					return a, nil
				}
				d.addEntry(m)
				runMachine(t, m)
				<-connected
				m.reconnect()
				<-applying

				params := json.RawMessage(`{"name":"managed-test"}`)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				canceled := make(chan error, 1)
				go func() {
					_, err := d.CallNode(ctx, machine, "launchers.models", params)
					canceled <- err
				}()
				synctest.Wait()
				select {
				case err := <-canceled:
					t.Fatalf("model discovery finished during catalog apply: %v", err)
				default:
				}
				cancel()
				if err := <-canceled; !errors.Is(err, context.Canceled) || !errors.Is(err, rpc.ErrNotSent) {
					t.Fatalf("canceling model discovery before catalog apply: %v", err)
				}

				found := make(chan error, 1)
				go func() {
					out, err := d.Call(t.Context(), devicewire.NodeCall{MachineID: machine, Method: "launchers.models", Params: params})
					if err == nil && !strings.Contains(string(out), `"agent":"claude"`) {
						err = fmt.Errorf("unexpected model response: %s", out)
					}
					found <- err
				}()
				synctest.Wait()
				allowApply()
				<-listing // Model discovery can proceed while the session list is still pending.
				synctest.Wait()
				select {
				case err := <-found:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("model discovery still waiting after catalog apply")
				}
				_, err := d.CallNode(t.Context(), machine, "launchers.models", json.RawMessage(`{"name":"missing-test"}`))
				if err == nil || err.Error() != `unknown launcher "missing-test"` {
					t.Fatalf("genuine unknown launcher: %v", err)
				}
				allowList()
				<-connected
			})
		})
	}
}

func TestLauncherModelsStopsWaitingWhenPeerCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newTestDevices(t)
		m := newMachine(d, MachineConfig{ID: "box"})
		m.peer, m.launchersReady = rpc.New("n", io.Discard), make(chan struct{})
		d.addEntry(m)
		result := make(chan error, 1)
		go func() {
			_, err := d.CallNode(t.Context(), "box", "launchers.models", json.RawMessage(`{"name":"managed-test"}`))
			result <- err
		}()
		synctest.Wait()
		m.peer.Close(rpc.ErrClosed)
		if err := <-result; !errors.Is(err, apierr.ErrOffline) {
			t.Fatalf("model call on an unconfigured closed peer: %v", err)
		}
	})
}
