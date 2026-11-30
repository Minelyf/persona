package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/rpc"
)

type gateInvalidateDevices struct {
	Devices
	mu    sync.Mutex
	ids   []string
	calls []string
	errs  map[string]error
}

func (d *gateInvalidateDevices) ConnectedNodeIDs() []string { return append([]string(nil), d.ids...) }

func (d *gateInvalidateDevices) CallNode(_ context.Context, id, method string, _ json.RawMessage) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, id+" "+method)
	if err := d.errs[id]; err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

func TestAssistantGateInvalidateBroadcastsAndIgnoresOldNodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "legacy text", err: fmt.Errorf("unknown method assistant.lark.invalidate")},
		{name: "structured code", err: &rpc.Error{Code: bus.CodeUnknownMethod, Message: "unsupported"}},
		{name: "wrapped legacy text", err: fmt.Errorf("node request: %w", &rpc.Error{Message: "unknown method assistant.lark.invalidate"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &gateInvalidateDevices{Devices: &fakeDevices{}, ids: []string{"new-node", "old-node"}, errs: map[string]error{"old-node": tc.err}}
			s := newTestService(t, &fakeHub{})
			s.devs = d
			b := NewBusHub(BusOptions{Devices: d})
			b.svc = s
			close(b.helloed)
			if _, err := b.Answer(context.Background(), "assistant.lark.invalidate", json.RawMessage(`{}`)); err != nil {
				t.Fatalf("invalidate with an older node: %v", err)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			sort.Strings(d.calls)
			want := []string{"new-node assistant.lark.invalidate", "old-node assistant.lark.invalidate"}
			if !reflect.DeepEqual(d.calls, want) {
				t.Fatalf("node calls = %v, want %v", d.calls, want)
			}
		})
	}
}
