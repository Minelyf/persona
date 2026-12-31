package controller

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	skydive "github.com/nwverse/persona/server/internal/skydive"
)

func TestModeClosedSetAndParse(t *testing.T) {
	for _, m := range []skydive.Mode{skydive.ModeCopilot, skydive.ModeAutopilot, skydive.ModeEmergencyStop} {
		if !m.Valid() {
			t.Fatalf("mode %q must be valid", m)
		}
		got, ok := skydive.ParseMode(string(m))
		if !ok || got != m {
			t.Fatalf("ParseMode(%q) = %q, %v", m, got, ok)
		}
	}
	if skydive.Mode("").Valid() || skydive.Mode("bogus").Valid() {
		t.Fatal("unknown mode must be invalid")
	}
	if _, ok := skydive.ParseMode("bogus"); ok {
		t.Fatal("ParseMode accepted an unknown mode")
	}
}

func TestStateJSONUsesNamedEnums(t *testing.T) {
	c := New()
	c.EmergencyStop("test")
	raw, err := json.Marshal(c.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Mode  string `json:"mode"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Mode != string(skydive.ModeEmergencyStop) || decoded.Phase != string(skydive.PhaseStopped) {
		t.Fatalf("decoded state = %+v", decoded)
	}
}

func TestAutopilotRequiresLeaseAndAuthorizesBatch(t *testing.T) {
	c := New()
	if _, err := c.SetMode(skydive.ModeAutopilot); err == nil {
		t.Fatal("autopilot without a lease must fail closed")
	} else {
		var se *skydive.Error
		if !errors.As(err, &se) || se.Code != skydive.CodeLeaseRequired {
			t.Fatalf("err = %v, want lease_required", err)
		}
	}
	if err := c.GrantLease(7, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
	if err := c.AuthorizeBatch(7, 3); err != nil {
		t.Fatalf("matching lease/approval must authorize: %v", err)
	}
	for _, tc := range []struct {
		lease, approval int64
		want            skydive.ErrorCode
	}{
		{6, 3, skydive.CodeStaleLease},
		{7, 2, skydive.CodeStaleApproval},
		{0, 3, skydive.CodeStaleLease},
		{7, 0, skydive.CodeStaleApproval},
	} {
		err := c.AuthorizeBatch(tc.lease, tc.approval)
		var se *skydive.Error
		if !errors.As(err, &se) || se.Code != tc.want {
			t.Fatalf("AuthorizeBatch(%d, %d) = %v, want %s", tc.lease, tc.approval, err, tc.want)
		}
	}
}

func TestEmergencyStopRevokesCancelsInterruptsAndLatches(t *testing.T) {
	c := New()
	if err := c.GrantLease(4, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
	if !c.Queue("click submit") || !c.Queue("type name") {
		t.Fatal("active autopilot must accept queued instructions")
	}
	var cancelled atomic.Int32
	var interrupted atomic.Value
	c.SetInterruptHook(func(kind skydive.InterruptKind) { interrupted.Store(kind) })
	done1 := c.RegisterInFlight(func() { cancelled.Add(1) })
	done2 := c.RegisterInFlight(func() { cancelled.Add(1) })
	defer done1()
	defer done2()

	report := c.EmergencyStop("owner pressed stop")
	if report.Cancelled != 2 || cancelled.Load() != 2 {
		t.Fatalf("cancelled = %d/%d, want 2", report.Cancelled, cancelled.Load())
	}
	if report.DroppedQueued != 2 || report.Replayed != 0 {
		t.Fatalf("queue report = %+v", report)
	}
	if !report.Interrupted || interrupted.Load() != skydive.InterruptEmergencyStop {
		t.Fatalf("interrupt = %v, want emergency_stop", interrupted.Load())
	}
	st := c.Snapshot()
	if st.Mode != skydive.ModeEmergencyStop || st.Phase != skydive.PhaseStopped || !st.Revoked || st.Queued != 0 {
		t.Fatalf("state after stop = %+v", st)
	}
	var se *skydive.Error
	if err := c.AuthorizeBatch(4, 2); !errors.As(err, &se) || se.Code != skydive.CodeStopped {
		t.Fatalf("batch after stop = %v, want skydive_stopped", err)
	}
	if _, err := c.SetMode(skydive.ModeCopilot); !errors.As(err, &se) || se.Code != skydive.CodeStopped {
		t.Fatalf("leaving stopped via SetMode = %v, want skydive_stopped", err)
	}
	if err := c.GrantLease(5, 3); !errors.As(err, &se) || se.Code != skydive.CodeStopped {
		t.Fatalf("lease after stop = %v, want skydive_stopped", err)
	}
	// Idempotent.
	if again := c.EmergencyStop("again"); again.State.Mode != skydive.ModeEmergencyStop || again.State.Phase != skydive.PhaseStopped {
		t.Fatalf("second stop = %+v", again)
	}
	if c.Queue("late") {
		t.Fatal("stopped controller accepted a queued instruction")
	}
}

func TestHumanPreemptedDowngradesAutopilotWithoutReplay(t *testing.T) {
	c := New()
	if err := c.GrantLease(9, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
	for _, ins := range []string{"click a", "click b", "click c"} {
		if !c.Queue(ins) {
			t.Fatalf("Queue(%q) refused", ins)
		}
	}
	var cancelled atomic.Int32
	var interrupted atomic.Value
	c.SetInterruptHook(func(kind skydive.InterruptKind) { interrupted.Store(kind) })
	start := time.Now()
	done := c.RegisterInFlight(func() { cancelled.Add(1) })
	defer done()
	report := c.HumanPreempted(12)
	elapsed := time.Since(start)
	if elapsed > 50*time.Millisecond {
		t.Fatalf("human_preempted cancellation took %v, want <= 50ms", elapsed)
	}
	if report.Cancelled != 1 || cancelled.Load() != 1 {
		t.Fatalf("cancelled = %d/%d", report.Cancelled, cancelled.Load())
	}
	if report.DroppedQueued != 3 || report.Replayed != 0 {
		t.Fatalf("queue report = %+v", report)
	}
	if !report.Interrupted || interrupted.Load() != skydive.InterruptHumanPreempt {
		t.Fatalf("interrupt = %v", interrupted.Load())
	}
	st := c.Snapshot()
	if st.Mode != skydive.ModeCopilot || st.Phase != skydive.PhasePaused || !st.HumanPreempted || !st.Revoked || st.Queued != 0 || st.HumanEpoch != 12 {
		t.Fatalf("state after preemption = %+v", st)
	}
	var se *skydive.Error
	if err := c.AuthorizeBatch(9, 5); !errors.As(err, &se) || se.Code != skydive.CodePaused {
		t.Fatalf("batch after preemption = %v, want skydive_paused", err)
	}
	if c.Queue("replay me") {
		t.Fatal("paused co-pilot must not queue instructions")
	}
	if c.Queued() != 0 {
		t.Fatalf("queued = %d, want 0", c.Queued())
	}
	// An explicit owner mode switch resumes co-pilot, but the old lease stays revoked.
	if _, err := c.SetMode(skydive.ModeCopilot); err != nil {
		t.Fatal(err)
	}
	if err := c.AuthorizeBatch(9, 5); err == nil {
		t.Fatal("revoked lease must stay refused after resuming co-pilot")
	}
}

func TestHumanPreemptedWhileStoppedStaysStopped(t *testing.T) {
	c := New()
	c.EmergencyStop("stop")
	var cancelled atomic.Int32
	c.RegisterInFlight(func() { cancelled.Add(1) })
	report := c.HumanPreempted(3)
	if report.Cancelled != 0 || cancelled.Load() != 1 {
		t.Fatalf("stopped preemption cancelled = %d/%d, want 0/1 (register cancels immediately)", report.Cancelled, cancelled.Load())
	}
	st := c.Snapshot()
	if st.Mode != skydive.ModeEmergencyStop || st.Phase != skydive.PhaseStopped || st.HumanEpoch != 3 {
		t.Fatalf("state = %+v", st)
	}
}

func TestResetIsExplicitAndClearsLatch(t *testing.T) {
	c := New()
	if err := c.GrantLease(5, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
	c.EmergencyStop("stop")
	st := c.Reset()
	if st.Mode != skydive.ModeCopilot || st.Phase != skydive.PhaseRunning || st.Revoked || st.HumanPreempted || st.LeaseEpoch != 0 || st.Generation != 1 {
		t.Fatalf("reset state = %+v", st)
	}
	var se *skydive.Error
	if err := c.AuthorizeBatch(5, 2); err == nil {
		t.Fatal("old batch after reset must be refused")
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); !errors.As(err, &se) || se.Code != skydive.CodeLeaseRequired {
		t.Fatalf("autopilot after reset without new lease = %v, want lease_required", err)
	}
	if err := c.GrantLease(5, 2); !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
		t.Fatalf("re-granting the old lease epoch after reset = %v, want stale_lease_epoch", err)
	}
	if err := c.GrantLease(6, 2); err != nil {
		t.Fatalf("new lease after reset: %v", err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatalf("autopilot with new lease: %v", err)
	}
	if err := c.AuthorizeBatch(5, 2); !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
		t.Fatalf("old batch after new lease = %v, want stale_lease_epoch", err)
	}
	if err := c.AuthorizeBatch(6, 2); err != nil {
		t.Fatalf("new batch after reset must authorize: %v", err)
	}
}

func TestResetAfterHumanPreemptionReturnsToCopilotAndRequiresNewLease(t *testing.T) {
	c := New()
	if err := c.GrantLease(9, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
	if !c.Queue("click") {
		t.Fatal("autopilot should queue")
	}
	var cancelled atomic.Int32
	c.RegisterInFlight(func() { cancelled.Add(1) })
	c.HumanPreempted(12)
	if cancelled.Load() != 1 {
		t.Fatalf("preemption cancelled = %d, want 1", cancelled.Load())
	}
	var se *skydive.Error
	if err := c.GrantLease(10, 6); !errors.As(err, &se) || se.Code != skydive.CodePaused {
		t.Fatalf("lease while paused = %v, want skydive_paused", err)
	}
	st := c.Reset()
	if st.Mode != skydive.ModeCopilot || st.Phase != skydive.PhaseRunning || st.HumanPreempted || st.Revoked || st.Queued != 0 || st.HumanEpoch != 12 || st.Generation != 1 {
		t.Fatalf("reset after preemption = %+v", st)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); !errors.As(err, &se) || se.Code != skydive.CodeLeaseRequired {
		t.Fatalf("autopilot after reset = %v, want lease_required", err)
	}
	if err := c.GrantLease(9, 5); !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
		t.Fatalf("old lease after reset = %v, want stale_lease_epoch", err)
	}
	if err := c.GrantLease(10, 6); err != nil {
		t.Fatalf("new lease after reset: %v", err)
	}
	if _, err := c.SetMode(skydive.ModeAutopilot); err != nil {
		t.Fatalf("autopilot with new lease: %v", err)
	}
	if err := c.AuthorizeBatch(9, 5); !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
		t.Fatalf("pre-preemption batch after reset = %v, want stale_lease_epoch", err)
	}
	if err := c.AuthorizeBatch(10, 6); err != nil {
		t.Fatalf("new batch after reset: %v", err)
	}
}

func TestConcurrentTransitionsRaceFree(t *testing.T) {
	c := New()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				done := c.RegisterInFlight(func() {})
				c.Queue("x")
				_, _ = c.SetMode(skydive.ModeCopilot)
				c.Snapshot()
				c.Queued()
				if j%17 == 0 {
					c.HumanPreempted(int64(i + j))
				}
				done()
			}
		}(i)
	}
	wg.Wait()
	c.EmergencyStop("race")
}
