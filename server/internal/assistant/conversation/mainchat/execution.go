package mainchat

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

const executionKey = "assistant.main_execution"

// logicalExecutionPorts are the root's existing logical-history and read-only physical-call boundaries. The optional
// interface keeps the standalone mainchat providers simple while letting the assistant observe an active segment.
type logicalExecutionPorts interface {
	HistoryLogicalConversation(ctx context.Context, machine, session string) (*db.LogicalConversation, error)
	PhysicalHistoryCall(ctx context.Context, machine, method string, params any, out any) error
}

// executionView is the reply of the main-runtime view.
type executionView struct {
	SessionID string `json:"session_id,omitempty"`
	MachineID string `json:"machine_id,omitempty"` // legacy main route only, never a location or the query target
	Proxy     string `json:"proxy,omitempty"`
	proto.AssistantExecution
}

// executionTarget is the physical segment an observation came from. The public session and route stay stable across a
// segment move, so the cache needs this identity to avoid carrying the old machine's location into the new segment.
type executionTarget struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	SegmentID string `json:"segment_id,omitempty"`
	Epoch     int64  `json:"epoch,omitempty"`
}

// executionRecord is the observation as stored. Its view fields stay flat for compatibility with older records; Target
// is absent from those, and loading treats the legacy route as the target.
type executionRecord struct {
	executionView
	Target executionTarget `json:"target,omitempty"`
}

// Execution is where the main conversation runs, as JSON for the apps. The zero Execution knows nothing.
type Execution struct{ view executionView }

func (e Execution) MarshalJSON() ([]byte, error) { return json.Marshal(e.view) }

// executionBook is the last confirmed observation, kept across link and manager restarts.
type executionBook struct {
	mu     sync.Mutex
	last   executionView
	target executionTarget
	loaded bool
}

// Execution asks the main conversation's machine where it runs; the last observation answers for one that is off.
func (c *Chat) Execution(ctx context.Context) Execution {
	return Execution{view: c.observe(ctx)}
}

func (c *Chat) observe(ctx context.Context) executionView {
	now := c.profiles.Profile(ctx)
	main := now.selection.main
	out := executionView{SessionID: main, AssistantExecution: proto.AssistantExecution{State: proto.ExecutionUnknown}}
	out.MachineID = c.sessions.ConfirmedMachine(ctx, now.selection, now.machine)
	if out.MachineID == "" {
		return out
	}
	if now.selection.machine == "" {
		// Remember a legacy main that was confirmed while its row was still available.
		machine := out.MachineID
		_ = c.profiles.Amend(ctx, func(p Profile) (Selection, error) { return p.selection.Bound(main, machine), nil })
	}
	// The main route can still name the machine the conversation left. Observe the active physical segment when the
	// logical store has one, while keeping out.MachineID as the route that clients compare with main_machine_id.
	target := executionTarget{MachineID: out.MachineID, SessionID: main}
	var physical logicalExecutionPorts
	if ports, ok := c.core.(logicalExecutionPorts); ok {
		if conversation, err := ports.HistoryLogicalConversation(ctx, out.MachineID, main); err == nil &&
			conversation != nil && !conversation.Deleted {
			if active, ok := conversation.Active(); ok && active.MachineID != "" && active.SessionID != "" {
				physical = ports
				target = executionTarget{
					MachineID: active.MachineID, SessionID: active.SessionID, SegmentID: active.ID, Epoch: conversation.Epoch,
				}
			}
		}
	}
	// The hub can move ownership before its configuration event arrives here.
	d, exists := c.core.Device(ctx, target.MachineID)
	if !exists {
		if target.MachineID == out.MachineID {
			out.MachineID = "" // the manager may no longer own this device
		}
		return out
	}
	if !d.Online && !d.Reachable {
		if d.StatusTimedOut {
			return c.withLast(ctx, out, target)
		}
		out.State = proto.ExecutionOffline
	} else {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var err error
		if physical != nil {
			err = physical.PhysicalHistoryCall(cctx, target.MachineID, assistantwire.DeviceAssistantExecution,
				map[string]string{"session_id": target.SessionID}, &out.AssistantExecution)
		} else {
			err = c.core.Call(cctx, target.MachineID, assistantwire.DeviceAssistantExecution,
				map[string]string{"session_id": target.SessionID}, &out.AssistantExecution)
		}
		cancel()
		if err != nil || out.State == "" {
			out.AssistantExecution = proto.AssistantExecution{State: proto.ExecutionUnknown}
		}
	}
	if out.Source == "runtime" {
		out.Proxy = d.Name
	}
	return c.withLast(ctx, out, target)
}

// withLast keeps one confirmed observation per active segment. A newer observation of a runtime without a location
// replaces any old one.
func (c *Chat) withLast(ctx context.Context, out executionView, target executionTarget) executionView {
	b := &c.execution
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.profiles.Profile(ctx).selection.main != out.SessionID {
		return out
	}
	st := c.core.Store()
	if !b.loaded {
		if st == nil {
			b.loaded = true
		} else {
			var record executionRecord
			if _, err := st.Setting(ctx, executionKey, &record); err == nil {
				b.loaded = true
				b.last = record.executionView
				b.target = record.Target
				if b.target == (executionTarget{}) && b.last.SessionID != "" {
					// A record written before segment-aware observations named only the route.
					b.target = executionTarget{MachineID: b.last.MachineID, SessionID: b.last.SessionID}
				}
			}
		}
	}
	last := b.last
	same := last.SessionID == out.SessionID && last.MachineID == out.MachineID && b.target == target
	if out.State == proto.ExecutionOffline || out.State == proto.ExecutionStopped {
		if same && (out.Source == "" || out.Source == last.Source) &&
			(out.Harness == "" || out.Harness == last.Harness) {
			if out.Location == nil {
				out.Location = last.Location
			}
			if out.Harness == "" {
				out.Harness, out.HarnessLabel = last.Harness, last.HarnessLabel
			}
			if out.Source == "" {
				out.Source, out.Proxy = last.Source, last.Proxy
			}
		}
		return out
	}
	if out.State != proto.ExecutionRunning || out.Source == "" {
		return out
	}
	if same && last.State == out.State && last.Source == out.Source && last.Proxy == out.Proxy &&
		last.Harness == out.Harness && last.HarnessLabel == out.HarnessLabel && sameLocation(last.Location, out.Location) {
		return out
	}
	record := executionRecord{executionView: out, Target: target}
	if st == nil || st.PutSetting(ctx, executionKey, record) == nil {
		b.last, b.target = out, target
	}
	return out
}

func sameLocation(a, b *proto.ExecutionLocation) bool {
	return a == b || a != nil && b != nil && *a == *b
}
