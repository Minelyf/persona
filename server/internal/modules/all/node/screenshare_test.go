//go:build !persona_without_screen_share && !persona_core_only

package node

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modules/screen-share/screenlink"
	"github.com/nwverse/persona/server/internal/moduleswitch"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/node/screenport"
	"github.com/nwverse/persona/server/internal/streams"
)

func init() { want = append(want, "screen-share") }

// Default build: every screen-share seam the node reads is present with the zero (all-on) switch and hidden when the
// hub switched screen-share off. The build-tag matrix (persona_without_screen_share, persona_core_only) is asserted
// by TestScreenShareFollowsTheBuildTags in node_test.go, which compiles under every tag.
func TestScreenSharePortsFollowSwitch(t *testing.T) {
	if screenport.New() == nil {
		t.Fatal("screen links factory missing in the default build")
	}
	if screenport.NewMedia(nil) == nil {
		t.Fatal("media factory missing in the default build")
	}
	if screenport.StatusFor(moduleswitch.Set{}) == nil {
		t.Fatal("status provider missing in the default build")
	}
	wrap := screenport.InputWrapFor(moduleswitch.Set{})
	if wrap == nil {
		t.Fatal("input wrap constructor missing in the default build")
	}
	if !screenport.MediaOn(moduleswitch.Set{}) {
		t.Fatal("media seam not on with the all-on switch")
	}

	off := moduleswitch.Off("screen-share")
	if screenport.MediaOn(off) {
		t.Fatal("media seam still on while screen-share is switched off")
	}
	if screenport.StatusFor(off) != nil {
		t.Fatal("status provider handed out while screen-share is switched off")
	}
	if screenport.InputWrapFor(off) != nil {
		t.Fatal("input wrap handed out while screen-share is switched off")
	}

	// The provided wrapper is the module's RFB record parser, not the raw connection.
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	if got := wrap(a, nil); got == nil || got == a {
		t.Fatalf("InputWrap returned %v, want the module's wrapper", got)
	}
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

// Exercise port.dial against the real node adapter. The module tests separately
// verify the same registry's direct route, token removal and relay fallback.
func TestScreenProviderRelayLifecycle(t *testing.T) {
	for _, end := range []string{"client stop", "disconnect", "deselect", "disable", "node disconnect", "identity change"} {
		t.Run(end, func(t *testing.T) {
			limits := screenlink.DefaultLimits
			limits.Grace, limits.Tick = 300*time.Millisecond, 10*time.Millisecond
			reg := screenlink.NewRegistry(limits, t.Logf)
			var links machineops.ScreenLinks
			links.Set(screenLinks{reg})
			t.Cleanup(links.EndAll)
			links.SetMachine("selected")
			local, source := net.Pipe()
			defer source.Close()
			stop, ok := links.BindProvider(func() bool { return true }, "selected", func(context.Context) (net.Conn, error) {
				return local, nil
			})
			if !ok {
				t.Fatal("selected source refused")
			}
			phone := providerRelay(t, &links)
			defer phone.Close()
			_ = phone.SetDeadline(time.Now().Add(2 * time.Second))
			_ = source.SetDeadline(time.Now().Add(2 * time.Second))
			read := func(kind byte) []byte {
				t.Helper()
				var size uint32
				if err := binary.Read(phone, binary.BigEndian, &size); err != nil || size == 0 || size > 1<<20 {
					t.Fatalf("frame size %d: %v", size, err)
				}
				b := make([]byte, size)
				if _, err := io.ReadFull(phone, b); err != nil || b[0] != kind {
					t.Fatalf("frame type %d, want %d: %v", b[0], kind, err)
				}
				return b[1:]
			}
			s := reg.Get("pair")
			var paths screenlink.Paths
			if s == nil || json.Unmarshal(read(screenlink.TypePaths), &paths) != nil || paths.Token == "" {
				t.Fatal("missing host session or relay token")
			}
			pixel := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 0, 1, 0}
			if _, err := source.Write(pixel); err != nil {
				t.Fatal(err)
			}
			data := read(screenlink.TypeData)
			if len(data) < 9 || data[0] != screenlink.RFB || binary.BigEndian.Uint64(data[1:9]) != 0 || !bytes.Equal(data[9:], pixel) {
				t.Fatal("wrong RFB update on the relay")
			}
			switch end {
			case "client stop":
				// Close RFB at upstream offset zero.
				if _, err := phone.Write([]byte{0, 0, 0, 10, screenlink.TypeClose, screenlink.RFB, 0, 0, 0, 0, 0, 0, 0, 0}); err != nil {
					t.Fatal(err)
				}
			case "disconnect":
				_ = phone.Close()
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
			if _, ok := s.Reattach(false); ok || reg.Len() != 0 {
				t.Fatal("session survived shutdown")
			}
			if _, err := source.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("provider remained connected: %v", err)
			}
		})
	}
}
