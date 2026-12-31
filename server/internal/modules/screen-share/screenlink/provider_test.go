package screenlink

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/node/screenport"
	"github.com/nwverse/persona/server/internal/streams"
)

// Use the loopback direct rig in place of the composition root's interface discovery.
type providerLinks struct{ *Registry }

func (l providerLinks) Open(pair string, rfb io.ReadWriteCloser) io.ReadWriteCloser {
	_, relay := l.Registry.Open(pair, rfb)
	return relay
}

func (l providerLinks) Get(pair string) screenport.Session {
	if s := l.Registry.Get(pair); s != nil {
		return s
	}
	return nil
}

func providerRelay(t *testing.T, links *machineops.ScreenLinks) net.Conn {
	t.Helper()
	forward := func(to **streams.Mux) func(string, any) error {
		return func(event string, payload any) error {
			b, err := json.Marshal(payload)
			if err == nil {
				(*to).Event(event, b)
			}
			return err
		}
	}
	var node, hub *streams.Mux
	node = streams.New(forward(&hub))
	hub = streams.New(forward(&node))
	t.Cleanup(node.CloseAll)
	t.Cleanup(hub.CloseAll)
	if err := hub.Open("relay"); err != nil {
		t.Fatal(err)
	}
	noMedia := func() screenport.Media {
		t.Fatal("a provider cannot authorize native capture")
		return nil
	}
	noInput := func(string, net.Conn) net.Conn {
		t.Fatal("a provider cannot start native input")
		return nil
	}
	d := machineops.NewPortDialer(nil, node, links, func() bool { return true }, noMedia, noInput, nil)
	res, err := d.Dial(t.Context(), []byte(`{"id":"relay","port":5900,"pair":"pair","link":true}`))
	if err != nil || res.(map[string]any)["link"] != 1 {
		t.Fatalf("port.dial = %v, %v", res, err)
	}
	phone, end := net.Pipe()
	hub.Start("relay", end)
	return phone
}

// Exercise the same client and TLS path as TestADirectRouteCarriesTheSession,
// with one raw, one-pixel RFB framebuffer update per route and input going back.
func TestProviderScreenRoutesAndRevocation(t *testing.T) {
	for _, end := range []string{"client stop", "disconnect", "deselect", "disable", "node disconnect", "identity change"} {
		t.Run(end, func(t *testing.T) {
			r := newDirectRig(t)
			var links machineops.ScreenLinks
			links.Set(providerLinks{r.reg})
			t.Cleanup(links.EndAll)
			links.SetMachine("selected")
			local, source := screenSharing(t)
			stop, ok := links.BindProvider(func() bool { return true }, "selected", func(context.Context) (net.Conn, error) {
				return local, nil
			})
			if !ok {
				t.Fatal("selected source refused")
			}
			p := newPhone(t, true)
			relay := p.carry(providerRelay(t, &links))
			paths := readPaths(t, p.next(TypePaths))
			s := r.reg.Get("pair")
			if s == nil || paths.Token == "" || len(paths.Candidates) != 1 {
				t.Fatal("missing host session or direct route")
			}
			var want []byte
			pixel := func(red byte, viaRelay bool) {
				t.Helper()
				waitFor(t, "active route", func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					active := s.chans[RFB].active
					return active != nil && active.relay == viaRelay
				})
				frame := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 0, red, 0}
				_ = source.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if _, err := source.Write(frame); err != nil {
					t.Fatal(err)
				}
				want = append(want, frame...)
				p.waitReceived(RFB, want)
			}
			pixel(1, true)
			dc, err := dialDirect(t, paths, []string{ALPN})
			if err != nil {
				t.Fatal(err)
			}
			direct := p.carry(dc)
			direct.send(TypeAttach, attachBody(paths.Token))
			p.next(TypeAttached)
			direct.send(TypeUse, chanOffset(RFB, p.offset(RFB)))
			if p.next(TypeResumed).via != direct {
				t.Fatal("direct route did not take over")
			}
			pixel(2, false)
			pointer := []byte{5, 1, 0, 0, 0, 0}
			direct.send(TypeData, chanOffset(RFB, 0), pointer)
			got := make([]byte, len(pointer))
			_ = source.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err := io.ReadFull(source, got); err != nil || !bytes.Equal(got, pointer) {
				t.Fatalf("pointer = %v, %v", got, err)
			}

			switch end {
			case "client stop":
				_ = dc.Close()
				pixel(3, true)
				relay.send(TypeClose, chanOffset(RFB, uint64(len(pointer))))
			case "disconnect":
				_ = relay.conn.Close() // even a live direct connection needs a hub relay
			case "deselect":
				stop()
			case "disable":
				links.EndAll()
			case "node disconnect":
				links.Set(nil)
			case "identity change":
				links.SetMachine("other")
			}
			select {
			case <-s.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("session did not end")
			}
			r.d.mu.Lock()
			_, live := r.d.sessions[tokenKey(paths.Token)]
			r.d.mu.Unlock()
			if _, ok := s.Reattach(false); ok || live || r.reg.Len() != 0 {
				t.Fatal("session or route token survived shutdown")
			}
			_ = source.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := source.Read(got); err != io.EOF {
				t.Fatalf("provider remained connected: %v", err)
			}
		})
	}
}
