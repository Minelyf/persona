package screenlink

import (
	"bytes"
	"io"
	"testing"
	"time"
)

// Exercise the same client and TLS path as TestADirectRouteCarriesTheSession,
// with one raw, one-pixel RFB framebuffer update per route and input going back.
func TestProviderScreenRoutesAndRevocation(t *testing.T) {
	for _, end := range []string{"client stop", "disconnect", "registry shutdown"} {
		t.Run(end, func(t *testing.T) {
			r := newDirectRig(t)
			local, source := screenSharing(t)
			s, first := r.reg.Open("pair", local)
			t.Cleanup(r.reg.EndAll)
			p := newPhone(t, true)
			relay := p.carry(first)
			paths := readPaths(t, p.next(TypePaths))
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
			case "registry shutdown":
				r.reg.EndAll()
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
