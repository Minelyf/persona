package durablehistory

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCommitWaitStopsActiveProjectionPollStormAndSettlesOnTurnEnd(t *testing.T) {
	h, st := newCountingSweepHost(t)
	now := time.Date(2030, 6, 1, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	itemRPCs := 0
	settled := false
	sessions := make([]proto.Session, 6)
	for i := range sessions {
		sessions[i] = proto.Session{
			SessionID: fmt.Sprintf("active-%d", i),
			Assistant: true,
			Status:    proto.StatusWorking,
			Rev:       100,
		}
	}

	h.HandleCalls(func(_ context.Context, _, method string, params any) (any, error) {
		raw, _ := json.Marshal(params)
		var p Params
		_ = json.Unmarshal(raw, &p)
		switch method {
		case assistantwire.DeviceSessionItems:
			mu.Lock()
			itemRPCs++
			isSettled := settled
			mu.Unlock()
			after := intValue(p.After)
			if isSettled {
				items := []proto.Item{}
				if after < 2 {
					items = append(items, proto.Item{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hi"})
					items = append(items, proto.Item{ID: "a2", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "done"})
				}
				return map[string]any{
					"items":            items,
					"history":          "h1",
					"from_seq":         after,
					"to_seq":           2,
					"committed_to_seq": 2,
				}, nil
			}
			// Working turn: seq 1 committed, seq 2 is an uncommitted live projection.
			items := []proto.Item{}
			if after < 1 {
				items = append(items, proto.Item{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hi"})
			}
			items = append(items, proto.Item{ID: "p2", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "thinking"})
			return map[string]any{
				"items":            items,
				"history":          "h1",
				"from_seq":         after,
				"to_seq":           2,
				"committed_to_seq": 1,
			}, nil
		case assistantwire.DeviceAssistantHandoff:
			return map[string]any{"summary": "settled summary"}, nil
		}
		return nil, fmt.Errorf("unexpected call %s", method)
	})

	c := New(h)
	UseClock(c, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	// Keep the 100ms wall-clock deltaWorker from racing with the fake clock; the loop invokes
	// syncActiveConversationDelta synchronously below.
	c.history.mu.Lock()
	c.history.deltaWorker = true
	c.history.mu.Unlock()
	t.Cleanup(c.stopDeltaWorker)
	c.history.quiet.next = map[string]time.Time{"pc": now.Add(24 * time.Hour)}
	h.setSessions("pc", sessions)

	// Simulate 20 minutes of 1-second sweep ticks + live projection signals across 6 active working sessions.
	// Pre-fix, commitPending unconditionally called Wake() without cooldown (~7,200 RPCs in 20 minutes).
	for sec := range 1200 {
		mu.Lock()
		now = now.Add(time.Second)
		mu.Unlock()
		if sec%5 == 0 {
			revs := map[string]int64{}
			for i := range sessions {
				sessions[i].Rev = int64(100 + sec)
				revs[sessions[i].SessionID] = sessions[i].Rev
			}
			h.setSessions("pc", sessions)
			raw, _ := json.Marshal(map[string]any{"revs": revs})
			c.Signal("pc", "sessions.revs", raw)
		}
		// Drain wake channel so we verify Sweep itself does not self-wake on commitPending.
		if w := c.Wakes(); w != nil {
			select {
			case <-w:
			default:
			}
		}
		c.Sweep(t.Context(), st)
		// Background delta sync must also respect commitWait while StatusWorking.
		c.syncActiveConversationDelta(searchKey{"pc", "active-0"})
	}

	mu.Lock()
	activeRPCs := itemRPCs
	mu.Unlock()
	// 6 sessions backing off 10s -> 20s -> 40s -> 60s over 20 minutes should make ~130-150 RPCs total,
	// down >97% from the ~7,200 RPCs/20min pre-fix storm.
	if activeRPCs > 220 {
		t.Fatalf("expected commitWait to pace 6 active projection sessions well below 220 RPCs over 20m, got %d", activeRPCs)
	}
	t.Logf("20-minute 6-session active projection RPCs: %d (vs ~7200 pre-fix 1s loop)", activeRPCs)

	// Sessions must still remain dirty until committed export lands.
	for _, s := range sessions {
		if !c.Dirty("pc", s.SessionID) {
			t.Fatalf("session %s must remain dirty while uncommitted projection tail is pending", s.SessionID)
		}
	}

	// Transition all sessions from StatusWorking -> StatusDone with exported tail:
	// commitWait must release immediately on the very next sweep without waiting for the 60s timer.
	mu.Lock()
	settled = true
	beforeSettle := itemRPCs
	mu.Unlock()
	for i := range sessions {
		sessions[i].Status = proto.StatusDone
		sessions[i].Rev = 2000
	}
	h.setSessions("pc", sessions)
	c.Sweep(t.Context(), st)

	mu.Lock()
	settleRPCs := itemRPCs - beforeSettle
	mu.Unlock()
	// Each of the 6 settled sessions runs 1 after_seq read + 1 Generation verification read = 12 RPCs.
	if settleRPCs < len(sessions) || settleRPCs > len(sessions)*2 {
		t.Fatalf("expected immediate settle sweep of all %d sessions (6..12 RPCs), got %d RPCs", len(sessions), settleRPCs)
	}
	for _, s := range sessions {
		hist, err := st.ConversationHistory(t.Context(), "pc", s.SessionID)
		if err != nil || hist == nil || hist.TailSeq == nil || *hist.TailSeq != 2 {
			t.Fatalf("session %s did not settle final committed tail=2: hist=%+v err=%v", s.SessionID, hist, err)
		}
		if !hist.SummaryKnown {
			t.Fatalf("session %s did not persist final summary after settling", s.SessionID)
		}
	}
}

func TestCommitWaitSettlingBackoffAndDirectSyncBypass(t *testing.T) {
	h, st := newCountingSweepHost(t)
	now := time.Date(2030, 6, 1, 13, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	calls := 0
	h.HandleCalls(func(_ context.Context, _, method string, params any) (any, error) {
		if method != assistantwire.DeviceSessionItems {
			return nil, fmt.Errorf("unexpected call %s", method)
		}
		mu.Lock()
		calls++
		mu.Unlock()
		return map[string]any{
			"items":            []proto.Item{{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hi"}, {ID: "p2", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "pending"}},
			"history":          "h1",
			"from_seq":         0,
			"to_seq":           2,
			"committed_to_seq": 1,
		}, nil
	})

	c := New(h)
	UseClock(c, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	t.Cleanup(c.stopDeltaWorker)
	c.history.quiet.next = map[string]time.Time{"pc": now.Add(time.Hour)}
	sess := proto.Session{SessionID: "s-settle", Assistant: true, Status: proto.StatusDone, Rev: 10}
	h.setSessions("pc", []proto.Session{sess})

	// First sweep hits commitPending -> records 3s settling commitWait.
	c.Sweep(t.Context(), st)
	if calls != 1 {
		t.Fatalf("expected 1 RPC on first sweep, got %d", calls)
	}

	// 1s later with unchanged Rev/change: Sweep must skip.
	mu.Lock()
	now = now.Add(time.Second)
	mu.Unlock()
	c.Sweep(t.Context(), st)
	if calls != 1 {
		t.Fatalf("settling commitWait must skip unchanged Sweep at +1s, got %d RPCs", calls)
	}

	// Direct Sync() (e.g. explicit pre-switch sync) must bypass commitWait immediately.
	if err := c.Sync(t.Context(), st, "pc", sess); err != nil {
		t.Fatalf("direct Sync failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("direct Sync must bypass commitWait, got %d RPCs", calls)
	}

	// A new Rev on the settling session releases commitWait immediately for Sweep too.
	sess.Rev = 11
	h.setSessions("pc", []proto.Session{sess})
	c.Sweep(t.Context(), st)
	if calls != 3 {
		t.Fatalf("Rev change on settling session must release commitWait immediately, got %d RPCs", calls)
	}
}
