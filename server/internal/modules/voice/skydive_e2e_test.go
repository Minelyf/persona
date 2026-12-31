package voice

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nwverse/persona/server/internal/proto"
)

func skydiveRealtimePlugin(t *testing.T, hub *fakeHub) (*Plugin, *fakeUpstream) {
	t.Helper()
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		if f["type"] == "session.update" {
			u.send(c, map[string]any{"type": "session.updated", "session": map[string]any{"output_modalities": []string{"audio"}}})
		}
	})
	pl := testPlugin(t, Config{Providers: []Provider{{ID: "rt", URL: up.url(), Key: "k", Dialect: DialectRealtime}}}, hub.server(t))
	return pl, up
}

func upstreamConn(t *testing.T, up *fakeUpstream) *websocket.Conn {
	t.Helper()
	var c *websocket.Conn
	waitFor(t, "upstream connected", func() bool {
		up.mu.Lock()
		defer up.mu.Unlock()
		if len(up.conns) == 0 {
			return false
		}
		c = up.conns[0]
		return true
	})
	return c
}

func skydiveStateOf(f map[string]any) (map[string]any, bool) {
	if f["type"] != "skydive_state" {
		return nil, false
	}
	st, ok := f["state"].(map[string]any)
	return st, ok
}

func validVoiceBatchJSON(t *testing.T) string {
	t.Helper()
	batch := map[string]any{
		"approval_revision": 2,
		"lease_epoch":       5,
		"tree_revision":     1,
		"total_timeout_ms":  5000,
		"steps": []any{
			map[string]any{"kind": "find", "id": "ok", "role": "AXButton", "title": "Continue"},
			map[string]any{"kind": "act", "action": map[string]any{"op": "click", "ref": "$ok"}},
		},
	}
	raw, err := json.Marshal(map[string]any{"machine_id": "mac-1", "session_id": "s1", "conversation": "c1", "batch": batch})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSkydiveRealtimeEndToEndFakeWire(t *testing.T) {
	hub := newFakeHub(t)
	pl, up := skydiveRealtimePlugin(t, hub)
	start := map[string]any{"type": "start", "skydive": map[string]any{
		"enabled": true, "video": true, "mode": "copilot", "lease_epoch": 5, "approval_revision": 2,
	}}
	a, conv := openCallForTest(t, pl, start, false)
	a.until(ofType("ready"))
	waitFor(t, "skydive call negotiated", func() bool { return conv.skydiveCall() != nil })
	sk := conv.skydiveCall()
	if sk.capabilities().Provider != skydiveProviderRealtime {
		t.Fatalf("provider = %q", sk.capabilities().Provider)
	}
	// The negotiated session.update carried the Skydive options.
	startFrame := up.next("session.update")
	if _, ok := startFrame["session"].(map[string]any)["skydive"]; !ok {
		t.Fatalf("session.update missing skydive options: %v", startFrame)
	}

	// Mode frame: co-pilot state is reported to the app and hub.
	a.send(map[string]any{"type": "skydive_mode", "mode": "autopilot", "lease_epoch": 5, "approval_revision": 2, "machine_id": "mac-1"})
	st := a.until(func(f map[string]any) bool {
		s, ok := skydiveStateOf(f)
		return ok && s["mode"] == "autopilot" && s["phase"] == "running"
	})
	if _, ok := skydiveStateOf(st); !ok {
		t.Fatal("missing skydive_state")
	}
	waitFor(t, "hub received mode change", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.skydiveModes) == 1 && hub.skydiveMode == "autopilot"
	})

	// Video frame: bounded queue drains into a realtime input_image item.
	a.send(map[string]any{"type": "skydive_video", "frame": b64([]byte{1, 2, 3}), "format": "jpeg", "width": 64, "height": 48, "seq": 1})
	up.nextMatch("input_image", func(f map[string]any) bool {
		b, _ := json.Marshal(f)
		return strings.Contains(string(b), "input_image") && strings.Contains(string(b), "data:image/jpeg;base64,AQID")
	})

	// Function call: skydive_control goes through the hub HTTP API with bindings intact and returns a typed result.
	c := upstreamConn(t, up)
	up.send(c, map[string]any{"type": "response.function_call_arguments.done", "call_id": "call-1", "name": "skydive_control", "arguments": validVoiceBatchJSON(t)})
	up.nextMatch("function_call_output", func(f map[string]any) bool {
		b, _ := json.Marshal(f)
		return strings.Contains(string(b), "function_call_output") && strings.Contains(string(b), `"call_id":"call-1"`)
	})
	waitFor(t, "hub received one control batch", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.skydiveBatches) == 1
	})
	hub.mu.Lock()
	batch := hub.skydiveBatches[0]["batch"].(map[string]any)
	approval, lease := batch["approval_revision"], batch["lease_epoch"]
	hub.mu.Unlock()
	if approval != float64(2) || lease != float64(5) {
		t.Fatalf("bindings changed: approval_revision=%v lease_epoch=%v", approval, lease)
	}

	// Native HID human_preempted: Autopilot downgrades to paused Co-pilot immediately and nothing is replayed.
	hub.mu.Lock()
	hub.skydivePreempt = true
	hub.mu.Unlock()
	up.send(c, map[string]any{"type": "response.function_call_arguments.done", "call_id": "call-2", "name": "skydive_control", "arguments": validVoiceBatchJSON(t)})
	a.until(func(f map[string]any) bool {
		s, ok := skydiveStateOf(f)
		return ok && s["mode"] == "copilot" && s["phase"] == "paused" && s["human_preempted"] == true
	})
	up.nextMatch("human preempt interrupt", func(f map[string]any) bool {
		b, _ := json.Marshal(f)
		return strings.Contains(string(b), "skydive_human_preempted")
	})
	// A later batch is refused locally and never reaches the hub (no replay).
	up.send(c, map[string]any{"type": "response.function_call_arguments.done", "call_id": "call-3", "name": "skydive_control", "arguments": validVoiceBatchJSON(t)})
	a.until(func(f map[string]any) bool {
		return f["type"] == "tool" && f["done"] == true
	})
	hub.mu.Lock()
	batches := len(hub.skydiveBatches)
	hub.mu.Unlock()
	if batches != 2 {
		t.Fatalf("paused co-pilot replayed a batch: hub saw %d batches, want 2", batches)
	}

	// Emergency Stop from the app latches stopped, cancels upstream work and reaches the hub.
	a.send(map[string]any{"type": "skydive_emergency_stop", "machine_id": "mac-1", "reason": "owner"})
	a.until(func(f map[string]any) bool {
		s, ok := skydiveStateOf(f)
		return ok && s["mode"] == "emergency_stop" && s["phase"] == "stopped"
	})
	up.nextMatch("emergency response.cancel", func(f map[string]any) bool {
		return f["type"] == "response.cancel"
	})
	waitFor(t, "hub received emergency stop", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.skydiveStops == 1
	})
	if st := sk.snapshot(); st.Mode != "emergency_stop" || st.Phase != "stopped" || !st.Revoked {
		t.Fatalf("local state after emergency stop = %+v", st)
	}
}

func TestSkydiveEmergencyStopCancelsInFlightBatch(t *testing.T) {
	hub := newFakeHub(t)
	pl, up := skydiveRealtimePlugin(t, hub)
	start := map[string]any{"type": "start", "skydive": map[string]any{
		"enabled": true, "video": false, "mode": "autopilot", "lease_epoch": 5, "approval_revision": 2,
	}}
	a, conv := openCallForTest(t, pl, start, false)
	a.until(ofType("ready"))
	waitFor(t, "skydive call negotiated", func() bool { return conv.skydiveCall() != nil })

	hold := make(chan struct{})
	hub.mu.Lock()
	hub.skydiveHold = hold
	hub.mu.Unlock()
	c := upstreamConn(t, up)
	up.send(c, map[string]any{"type": "response.function_call_arguments.done", "call_id": "call-hold", "name": "skydive_control", "arguments": validVoiceBatchJSON(t)})
	waitFor(t, "in-flight batch reached hub", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.skydiveBatches) == 1
	})
	began := time.Now()
	a.send(map[string]any{"type": "skydive_emergency_stop", "machine_id": "mac-1", "reason": "owner"})
	waitFor(t, "in-flight batch cancelled by emergency stop", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.skydiveCancelled == 1
	})
	if elapsed := time.Since(began); elapsed > 2*time.Second {
		t.Fatalf("emergency stop cancellation took %v", elapsed)
	}
	a.until(func(f map[string]any) bool {
		s, ok := skydiveStateOf(f)
		return ok && s["mode"] == "emergency_stop" && s["phase"] == "stopped"
	})
	close(hold)
}

func TestSkydiveProtectedAppAndSecretRefusedLocally(t *testing.T) {
	sk := newSkydiveCall(skydiveCapabilities{Provider: skydiveProviderFake, Video: true, FunctionCalling: true, ToolResult: true, Interruption: true, Mode: true},
		true, "autopilot", 5, 2, defaultVideoLimits(), nil)
	if err := sk.authorizeBatch(5, 2); err != nil {
		t.Fatalf("active lease should authorize: %v", err)
	}
	// Protected app refusal.
	protected := `{"machine_id":"mac-1","app":"System Settings","batch":{"approval_revision":2,"lease_epoch":5,"tree_revision":1,"total_timeout_ms":5000,"steps":[{"kind":"find","query":"Continue"}]}}`
	if err := validateVoiceBatch("System Settings", protoBatchFromJSON(t, protected)); err == nil {
		t.Fatal("protected app batch must be refused")
	}
	secret := `{"machine_id":"mac-1","batch":{"approval_revision":2,"lease_epoch":5,"tree_revision":1,"total_timeout_ms":5000,"steps":[{"kind":"find","query":"op://vault/item/password"}]}}`
	if err := validateVoiceBatch("", protoBatchFromJSON(t, secret)); err == nil {
		t.Fatal("secret reference batch must be refused")
	}
	// Stale lease epoch fails closed.
	stale := `{"machine_id":"mac-1","batch":{"approval_revision":2,"lease_epoch":4,"tree_revision":1,"total_timeout_ms":5000,"steps":[{"kind":"find","query":"Continue"}]}}`
	if err := sk.authorizeBatch(protoBatchFromJSON(t, stale).LeaseEpoch, protoBatchFromJSON(t, stale).ApprovalRevision); err == nil {
		t.Fatal("stale lease epoch must fail closed")
	}
}

func protoBatchFromJSON(t *testing.T, args string) (batch proto.ControlBatch) {
	t.Helper()
	var in skydiveControlArgs
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		t.Fatal(err)
	}
	return in.Batch
}
