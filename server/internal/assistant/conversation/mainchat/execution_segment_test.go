package mainchat

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

// segmentExecutionCore adds the root's two existing physical-read boundaries to the mainchat fake.
type segmentExecutionCore struct {
	*providers
	conversation *db.LogicalConversation
}

func (c *segmentExecutionCore) HistoryLogicalConversation(context.Context, string, string) (*db.LogicalConversation, error) {
	return c.conversation, nil
}

func (c *segmentExecutionCore) PhysicalHistoryCall(ctx context.Context, machine, method string, params, out any) error {
	return c.Call(ctx, machine, method, params, out)
}

func (c *segmentExecutionCore) chat() *Chat {
	p := c.providers
	return New(c, p, p, p, p, p, p, p)
}

func TestExecutionFollowsActiveSegmentWithoutReusingOldCache(t *testing.T) {
	onBothStores(t, func(t *testing.T, p *providers) {
		const main = "logical-main"
		p.withMain(main)
		// The default computer moved to linux while the main route still names the old Mac.
		p.profile.selection = p.profile.selection.Chosen(main, "mac")
		p.profile.machine = "linux"
		p.SetDevices(
			assistantwire.Device{ID: "mac", Name: "Mac", Online: true},
			assistantwire.Device{ID: "linux", Name: "devbox-linux", Online: true},
			assistantwire.Device{ID: "offline", Name: "offline-box"},
		)
		conversation := &db.LogicalConversation{
			MachineID: "mac", SessionID: main, Epoch: 2,
			Segments: []logwire.Segment{
				{ID: "seg-1", MachineID: "mac", SessionID: "physical-mac", State: "retired"},
				{ID: "seg-2", MachineID: "linux", SessionID: "physical-linux", State: "active"},
			},
		}
		core := &segmentExecutionCore{providers: p, conversation: conversation}
		var queries [][2]string
		p.HandleCalls(func(_ context.Context, machine, method string, params any) (any, error) {
			if method != assistantwire.DeviceAssistantExecution {
				t.Errorf("unexpected method %s", method)
			}
			values, ok := params.(map[string]string)
			if !ok {
				t.Fatalf("execution params are %T", params)
			}
			queries = append(queries, [2]string{machine, values["session_id"]})
			return proto.AssistantExecution{
				State: proto.ExecutionRunning, Source: "runtime", Harness: "codex",
				Location: &proto.ExecutionLocation{Host: "linux-host"},
			}, nil
		})

		got := core.chat().observe(t.Context())
		if got.SessionID != main || got.MachineID != "mac" {
			t.Fatalf("public session or legacy route changed: %+v", got)
		}
		if got.State != proto.ExecutionRunning || got.Proxy != "devbox-linux" ||
			got.Location == nil || got.Location.Host != "linux-host" {
			t.Fatalf("active segment report: %+v", got)
		}
		if len(queries) != 1 || queries[0] != [2]string{"linux", "physical-linux"} {
			t.Fatalf("execution queries = %v, want only the active physical segment", queries)
		}

		// Move the active segment to an offline machine and use a new Chat, so the observation book must reload from
		// the store when one exists. The old location/proxy belong to seg-2, not the unchanged public session/route.
		conversation.Epoch = 3
		for i := range conversation.Segments {
			if conversation.Segments[i].State == "active" {
				conversation.Segments[i].State = "retired"
			}
		}
		conversation.Segments = append(conversation.Segments, logwire.Segment{
			ID: "seg-3", MachineID: "offline", SessionID: "physical-offline", State: "active",
		})
		got = core.chat().observe(t.Context())
		if got.State != proto.ExecutionOffline || got.MachineID != "mac" || got.Location != nil ||
			got.Proxy != "" || got.Harness != "" {
			t.Fatalf("old segment observation leaked into the new one: %+v", got)
		}
		if len(queries) != 1 {
			t.Fatalf("offline segment was queried: %v", queries)
		}
	})
}
