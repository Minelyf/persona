package sessionops_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/taskworkspace"
)

// TestWorkspaceReclaimConcurrentDisplayRefreshDoesNotFailSuperseded verifies
// end-to-end over node RPC that overlapping background display refreshes
// (sessions.list / poll) and strict task.workspace.reclaim occupancy checks
// never fail with task_workspace_operation_unknown due to SnapSeq / mergeGen
// supersession, and that the reclaim observes live occupancy accurately.
func TestWorkspaceReclaimConcurrentDisplayRefreshDoesNotFailSuperseded(t *testing.T) {
	n := startNodeWith(t, nil, nil)
	h := n.listenTerminal()
	n.configure()

	req, root := prepareManagedWorkspaceForSession(t, n, "ws_concurrent_reclaim", "op_concurrent_reclaim", "launch_conc_1", thread)
	writeCompletedCodexRollout(t, n.codexHome, thread, root)

	// Mark the launch stopped and release its lease so reclaim proceeds to
	// inspectIdleWorkspace -> host.Refresh(ctx).
	h.mu.Lock()
	h.agentCwd = root
	h.agentLeft = true
	h.mu.Unlock()
	if rel := callTaskWorkspace(t, n, "release", req); rel.Error != nil {
		t.Fatalf("release: %+v", rel)
	}

	// Deterministic barrier: pause the first session.snapshot triggered by a
	// display refresh (sessions.list), then start task.workspace.reclaim and
	// pause its strict snapshot as well. While the strict snapshot is paused,
	// release the earlier display refresh so its AcceptAnswers/setAgentsAtGen
	// overlaps and also queue a second display refresh behind the strict gate.
	firstDisplayEntered := make(chan struct{})
	firstDisplayRelease := make(chan struct{})
	strictEntered := make(chan struct{})
	strictRelease := make(chan struct{})
	var snapshotCalls atomic.Int32

	h.setBeforeAnswer(func(method string, _ json.RawMessage) {
		if method != "session.snapshot" {
			return
		}
		switch snapshotCalls.Add(1) {
		case 1:
			close(firstDisplayEntered)
			<-firstDisplayRelease
		case 2:
			close(strictEntered)
			<-strictRelease
		}
	})

	listDone := make(chan reply, 1)
	go func() {
		listDone <- n.call("sessions.list", map[string]any{"refresh": true})
	}()
	<-firstDisplayEntered

	// While the display refresh holds an earlier SnapSeq in flight, start
	// task.workspace.reclaim and wait until its strict snapshot enters Herdr.
	reclaimReq := req
	reclaimReq.Reclaim = &taskworkspace.ReclaimRequest{Attempt: 1}
	reclaimDone := make(chan taskworkspace.Record, 1)
	go func() {
		rep := n.call(taskworkspace.MethodPrefix+taskworkspace.ReclaimMethod, reclaimReq)
		if rep.result == "" {
			t.Errorf("task.workspace.reclaim rpc failed: %+v", rep)
			reclaimDone <- taskworkspace.Record{}
			return
		}
		var out taskworkspace.Record
		if err := json.Unmarshal([]byte(rep.result), &out); err != nil {
			t.Errorf("decode reclaim: %v (%s)", err, rep.result)
		}
		reclaimDone <- out
	}()
	<-strictEntered

	// Queue a second display refresh while the strict refresh is in flight;
	// RefreshGate must keep it from advancing SnapSeq and superseding the strict one.
	secondListDone := make(chan reply, 1)
	go func() {
		secondListDone <- n.call("sessions.list", map[string]any{"refresh": true})
	}()

	// Release the earlier display refresh first so it commits while strict is
	// mid-flight, then release the strict snapshot.
	close(firstDisplayRelease)
	if rep := <-listDone; rep.result == "" {
		t.Fatalf("first sessions.list failed: %+v", rep)
	}
	close(strictRelease)

	if rep := <-secondListDone; rep.result == "" {
		t.Fatalf("second sessions.list failed: %+v", rep)
	}
	rec := <-reclaimDone
	if rec.Error != nil {
		t.Fatalf("reclaim failed under concurrent display refresh: code=%q reason=%q rec=%+v", rec.Error.Code, rec.Error.Reason, rec)
	}
	if rec.State != "removed" {
		t.Fatalf("reclaim state = %q, want removed (rec=%+v)", rec.State, rec)
	}
	if snapshotCalls.Load() < 3 {
		t.Fatalf("expected >=3 snapshots (display + strict + queued display), got %d", snapshotCalls.Load())
	}

	// Verify live occupancy is still caught accurately after concurrent refresh:
	// prepare a second workspace, put an active Claude agent inside its root,
	// and confirm reclaim refuses with worktree_in_use (not operation_unknown
	// and never falsely removes it).
	const busyThread = "22222222-3333-4444-8555-666666666666"
	req2, root2 := prepareManagedWorkspaceForSession(t, n, "ws_concurrent_busy", "op_concurrent_busy", "launch_conc_2", busyThread)
	writeCompletedCodexRollout(t, n.codexHome, busyThread, root2)
	h.setBeforeAnswer(nil)
	if rel := callTaskWorkspace(t, n, "release", req2); rel.Error != nil {
		t.Fatalf("release ws2: %+v", rel)
	}
	h.mu.Lock()
	h.agentLeft = false
	h.mu.Unlock()
	h.configureClaude("claude-live-ws2", proto.StatusWorking, root2)

	reclaimBusy := req2
	reclaimBusy.Reclaim = &taskworkspace.ReclaimRequest{Attempt: 1}
	rep2 := n.call(taskworkspace.MethodPrefix+taskworkspace.ReclaimMethod, reclaimBusy)
	if rep2.result == "" {
		t.Fatalf("reclaim busy rpc failed: %+v", rep2)
	}
	var rec2 taskworkspace.Record
	if err := json.Unmarshal([]byte(rep2.result), &rec2); err != nil {
		t.Fatalf("decode reclaim busy: %v", err)
	}
	if rec2.Error == nil || rec2.Error.Code != "worktree_in_use" {
		t.Fatalf("live agent in workspace must refuse with worktree_in_use, got %+v", rec2)
	}
}

// TestWorkspaceReclaimHostFailureStillFailsClosed verifies that a genuine host
// snapshot error still fails closed with operation_unknown and preserves the
// underlying host error reason (never swallowed by supersession retry).
func TestWorkspaceReclaimHostFailureStillFailsClosed(t *testing.T) {
	n := startNodeWith(t, nil, nil)
	h := n.listenTerminal()
	n.configure()

	req, root := prepareManagedWorkspaceForSession(t, n, "ws_fail_closed", "op_fail_closed", "launch_fail_1", thread)
	writeCompletedCodexRollout(t, n.codexHome, thread, root)
	h.mu.Lock()
	h.agentCwd = root
	h.agentLeft = true
	h.mu.Unlock()
	if rel := callTaskWorkspace(t, n, "release", req); rel.Error != nil {
		t.Fatalf("release: %+v", rel)
	}

	h.mu.Lock()
	h.errors = map[string]herdrError{
		"session.snapshot": {Code: "internal_error", Message: "herdr snapshot unavailable"},
	}
	h.mu.Unlock()

	reclaimReq := req
	reclaimReq.Reclaim = &taskworkspace.ReclaimRequest{Attempt: 1}
	rep := n.call(taskworkspace.MethodPrefix+taskworkspace.ReclaimMethod, reclaimReq)
	if rep.result == "" {
		t.Fatalf("reclaim rpc failed: %+v", rep)
	}
	var rec taskworkspace.Record
	if err := json.Unmarshal([]byte(rep.result), &rec); err != nil {
		t.Fatalf("decode reclaim: %v", err)
	}
	if rec.Error == nil || rec.Error.Code != "operation_unknown" {
		t.Fatalf("host snapshot failure must fail closed with operation_unknown, got %+v", rec)
	}
	if !strings.Contains(rec.Error.Reason, "herdr snapshot unavailable") {
		t.Fatalf("expected underlying snapshot error in reason, got %q", rec.Error.Reason)
	}
}

// TestVerifySwitchIdleFailsClosedWhenSupersededByConcurrentRefresh verifies
// that the resident update proof path (proof != nil) never retries and still
// fails closed when a concurrent display refresh supersedes its snapshot seq.
func TestVerifySwitchIdleFailsClosedWhenSupersededByConcurrentRefresh(t *testing.T) {
	n := startNodeWith(t, nil, nil)
	h := n.listenTerminal()
	n.configure()

	h.mu.Lock()
	h.agentLeft = true
	h.mu.Unlock()

	if !n.node.VerifySwitchIdle(t.Context()) {
		t.Fatal("baseline VerifySwitchIdle unexpectedly false")
	}

	switchEntered := make(chan struct{})
	switchRelease := make(chan struct{})
	displayEntered := make(chan struct{})
	var calls atomic.Int32
	h.setBeforeAnswer(func(method string, _ json.RawMessage) {
		if method != "session.snapshot" {
			return
		}
		switch calls.Add(1) {
		case 1:
			close(switchEntered)
			<-switchRelease
		case 2:
			close(displayEntered)
		}
	})

	switchDone := make(chan bool, 1)
	go func() {
		switchDone <- n.node.VerifySwitchIdle(t.Context())
	}()
	<-switchEntered

	// VerifySwitchIdle passes proof != nil, which does not acquire the strict
	// workspace gate and must fail closed if a concurrent display refresh
	// advances SnapSeq while the idle check snapshot is in flight.
	listDone := make(chan reply, 1)
	go func() {
		listDone <- n.call("sessions.list", map[string]any{"refresh": true})
	}()
	<-displayEntered
	close(switchRelease)

	if rep := <-listDone; rep.result == "" {
		t.Fatalf("concurrent sessions.list failed: %+v", rep)
	}
	if idle := <-switchDone; idle {
		t.Fatal("VerifySwitchIdle passed despite concurrent refresh superseding its snapshot")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("VerifySwitchIdle must not retry on supersession; snapshot calls = %d, want 2", got)
	}

	// Confirm context cancellation still fails closed on VerifySwitchIdle.
	h.setBeforeAnswer(nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) || n.node.VerifySwitchIdle(ctx) {
		t.Fatal("canceled VerifySwitchIdle must fail closed")
	}
}

// TestWorkspaceReclaimConcurrentStrictRefreshesSerializeCleanly verifies that
// two concurrent strict workspace reclaims serialize through RefreshGate rather
// than advancing each other's SnapSeq and failing with operation_unknown.
func TestWorkspaceReclaimConcurrentStrictRefreshesSerializeCleanly(t *testing.T) {
	n := startNodeWith(t, nil, nil)
	h := n.listenTerminal()
	n.configure()

	const thread2 = "33333333-4444-4555-8666-777777777777"
	req1, root1 := prepareManagedWorkspaceForSession(t, n, "ws_strict_a", "op_strict_a", "launch_sa_1", thread)
	req2, root2 := prepareManagedWorkspaceForSession(t, n, "ws_strict_b", "op_strict_b", "launch_sb_1", thread2)
	writeCompletedCodexRollout(t, n.codexHome, thread, root1)
	writeCompletedCodexRollout(t, n.codexHome, thread2, root2)

	h.mu.Lock()
	h.agentLeft = true
	h.mu.Unlock()
	if rel := callTaskWorkspace(t, n, "release", req1); rel.Error != nil {
		t.Fatalf("release ws1: %+v", rel)
	}
	if rel := callTaskWorkspace(t, n, "release", req2); rel.Error != nil {
		t.Fatalf("release ws2: %+v", rel)
	}

	firstStrictEntered := make(chan struct{})
	firstStrictRelease := make(chan struct{})
	var snapshotCalls atomic.Int32
	var activeSnapshots atomic.Int32
	var maxConcurrent atomic.Int32

	h.setBeforeAnswer(func(method string, _ json.RawMessage) {
		if method != "session.snapshot" {
			return
		}
		cur := activeSnapshots.Add(1)
		defer activeSnapshots.Add(-1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		if snapshotCalls.Add(1) == 1 {
			close(firstStrictEntered)
			<-firstStrictRelease
		}
	})

	callReclaim := func(r taskworkspace.Request) chan taskworkspace.Record {
		ch := make(chan taskworkspace.Record, 1)
		r.Reclaim = &taskworkspace.ReclaimRequest{Attempt: 1}
		go func() {
			rep := n.call(taskworkspace.MethodPrefix+taskworkspace.ReclaimMethod, r)
			if rep.result == "" {
				t.Errorf("reclaim %s rpc failed: %+v", r.WorkspaceID, rep)
				ch <- taskworkspace.Record{}
				return
			}
			var out taskworkspace.Record
			if err := json.Unmarshal([]byte(rep.result), &out); err != nil {
				t.Errorf("decode reclaim %s: %v", r.WorkspaceID, err)
			}
			ch <- out
		}()
		return ch
	}

	done1 := callReclaim(req1)
	<-firstStrictEntered
	done2 := callReclaim(req2)
	close(firstStrictRelease)

	rec1, rec2 := <-done1, <-done2
	if rec1.Error != nil || rec1.State != "removed" {
		t.Fatalf("reclaim 1 failed: %+v", rec1)
	}
	if rec2.Error != nil || rec2.State != "removed" {
		t.Fatalf("reclaim 2 failed: %+v", rec2)
	}
	if snapshotCalls.Load() < 2 {
		t.Fatalf("expected >=2 strict snapshots, got %d", snapshotCalls.Load())
	}
}
