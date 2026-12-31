package controller

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	skydive "github.com/nwverse/persona/server/internal/skydive"
)

// TestRapidInterleavedTransitionsPreserveSafetyInvariants drives random interleavings of lease grants, mode changes,
// batch authorization, human preemption, emergency stop, reset and concurrent cancellation, and checks the safety
// invariants after every step: no batch outside autopilot, monotonic lease epochs, zero replay after preemption or
// stop, and recovery only through an explicit reset followed by a fresh lease.
func TestRapidInterleavedTransitionsPreserveSafetyInvariants(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c := New()
		var maxEpoch int64
		var generation int64
		var cancelled atomic.Int32
		var doneMu sync.Mutex
		var doneFns []func()
		defer func() {
			doneMu.Lock()
			defer doneMu.Unlock()
			for _, done := range doneFns {
				done()
			}
		}()
		register := func(cancel func()) func() {
			done := c.RegisterInFlight(cancel)
			doneMu.Lock()
			doneFns = append(doneFns, done)
			doneMu.Unlock()
			return done
		}

		steps := rapid.IntRange(1, 80).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			op := rapid.IntRange(0, 7).Draw(t, "op")
			switch op {
			case 0:
				epoch := rapid.Int64Range(1, 200).Draw(t, "leaseEpoch")
				approval := rapid.Int64Range(1, 50).Draw(t, "approvalRevision")
				before := c.Snapshot()
				err := c.GrantLease(epoch, approval)
				var se *skydive.Error
				switch {
				case before.Mode == skydive.ModeEmergencyStop || before.Phase == skydive.PhaseStopped:
					if !errors.As(err, &se) || se.Code != skydive.CodeStopped {
						t.Fatalf("grant in stopped state = %v, want skydive_stopped", err)
					}
				case before.HumanPreempted || before.Phase == skydive.PhasePaused:
					if !errors.As(err, &se) || se.Code != skydive.CodePaused {
						t.Fatalf("grant in paused state = %v, want skydive_paused", err)
					}
				case epoch <= maxEpoch:
					if !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
						t.Fatalf("non-monotonic lease %d after %d = %v, want stale_lease_epoch", epoch, maxEpoch, err)
					}
				default:
					if err != nil {
						t.Fatalf("fresh lease %d after %d refused: %v", epoch, maxEpoch, err)
					}
					maxEpoch = epoch
					st := c.Snapshot()
					if st.LeaseEpoch != epoch || st.ApprovalRevision != approval || st.Revoked {
						t.Fatalf("granted lease state = %+v", st)
					}
				}
			case 1:
				mode := []skydive.Mode{skydive.ModeCopilot, skydive.ModeAutopilot, skydive.ModeEmergencyStop}[rapid.IntRange(0, 2).Draw(t, "mode")]
				before := c.Snapshot()
				_, err := c.SetMode(mode)
				var se *skydive.Error
				switch {
				case mode == skydive.ModeEmergencyStop:
					if err != nil {
						t.Fatalf("emergency stop via SetMode: %v", err)
					}
				case before.Mode == skydive.ModeEmergencyStop || before.Phase == skydive.PhaseStopped:
					if !errors.As(err, &se) || se.Code != skydive.CodeStopped {
						t.Fatalf("mode switch out of stopped = %v, want skydive_stopped", err)
					}
				case mode == skydive.ModeAutopilot && (before.LeaseEpoch <= 0 || before.Revoked || before.HumanPreempted):
					if !errors.As(err, &se) || se.Code != skydive.CodeLeaseRequired {
						t.Fatalf("autopilot without active lease = %v, want lease_required", err)
					}
				default:
					if err != nil {
						t.Fatalf("SetMode(%s) from %+v: %v", mode, before, err)
					}
					st := c.Snapshot()
					if st.Mode != mode || st.Phase != skydive.PhaseRunning {
						t.Fatalf("state after SetMode(%s) = %+v", mode, st)
					}
				}
			case 2:
				st := c.Snapshot()
				allowed := st.Mode == skydive.ModeAutopilot && st.Phase == skydive.PhaseRunning
				allowed = allowed && !st.Revoked && !st.HumanPreempted && st.LeaseEpoch > 0 && st.ApprovalRevision > 0
				err := c.AuthorizeBatch(st.LeaseEpoch, st.ApprovalRevision)
				if allowed {
					if err != nil {
						t.Fatalf("authorized autopilot batch refused: %v (state %+v)", err, st)
					}
					if !c.Queue("step") {
						t.Fatalf("running autopilot refused queued instruction: %+v", st)
					}
				} else {
					if err == nil {
						t.Fatalf("non-autopilot authorized a batch: %+v", st)
					}
					if c.Queue("step") {
						t.Fatalf("non-autopilot queued an instruction: %+v", st)
					}
				}
				var fired atomic.Bool
				done := register(func() { fired.Store(true); cancelled.Add(1) })
				if rapid.Bool().Draw(t, "cancelNow") {
					done()
				}
			case 3:
				epoch := rapid.Int64Range(0, 100).Draw(t, "humanEpoch")
				var preCancelled atomic.Bool
				done := register(func() { preCancelled.Store(true); cancelled.Add(1) })
				report := c.HumanPreempted(epoch)
				if !preCancelled.Load() {
					t.Fatalf("human preemption did not cancel in-flight work synchronously")
				}
				done()
				st := c.Snapshot()
				if st.Mode == skydive.ModeEmergencyStop || st.Phase == skydive.PhaseStopped {
					if st.Mode != skydive.ModeEmergencyStop || st.Phase != skydive.PhaseStopped || st.Queued != 0 {
						t.Fatalf("stopped preemption state = %+v", st)
					}
				} else if st.Mode != skydive.ModeCopilot || st.Phase != skydive.PhasePaused || !st.HumanPreempted || st.Queued != 0 || report.Replayed != 0 {
					t.Fatalf("state after preemption = %+v report = %+v", st, report)
				}
				if st.HumanEpoch < epoch {
					t.Fatalf("human epoch = %d, want >= %d", st.HumanEpoch, epoch)
				}
			case 4:
				var stopCancelled atomic.Bool
				done := register(func() { stopCancelled.Store(true); cancelled.Add(1) })
				report := c.EmergencyStop("rapid")
				if !stopCancelled.Load() {
					t.Fatalf("emergency stop did not cancel in-flight work synchronously")
				}
				done()
				st := c.Snapshot()
				if st.Mode != skydive.ModeEmergencyStop || st.Phase != skydive.PhaseStopped || st.Queued != 0 || report.Replayed != 0 {
					t.Fatalf("state after emergency stop = %+v report = %+v", st, report)
				}
				var se *skydive.Error
				if _, err := c.SetMode(skydive.ModeCopilot); !errors.As(err, &se) || se.Code != skydive.CodeStopped {
					t.Fatalf("leaving stopped via SetMode = %v, want skydive_stopped", err)
				}
				if err := c.GrantLease(maxEpoch+1, 1); !errors.As(err, &se) || se.Code != skydive.CodeStopped {
					t.Fatalf("lease after stop = %v, want skydive_stopped", err)
				}
			case 5:
				st := c.Reset()
				generation++
				if st.Mode != skydive.ModeCopilot || st.Phase != skydive.PhaseRunning || st.Revoked || st.HumanPreempted || st.LeaseEpoch != 0 || st.ApprovalRevision != 0 || st.Queued != 0 || st.Generation != generation {
					t.Fatalf("state after reset = %+v, want generation %d", st, generation)
				}
				var se *skydive.Error
				if _, err := c.SetMode(skydive.ModeAutopilot); !errors.As(err, &se) || se.Code != skydive.CodeLeaseRequired {
					t.Fatalf("autopilot right after reset = %v, want lease_required", err)
				}
				if maxEpoch > 0 {
					if err := c.GrantLease(maxEpoch, 1); !errors.As(err, &se) || se.Code != skydive.CodeStaleLease {
						t.Fatalf("re-granting old epoch %d after reset = %v, want stale_lease_epoch", maxEpoch, err)
					}
				}
			case 6:
				var wg sync.WaitGroup
				for j := 0; j < 4; j++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						done := c.RegisterInFlight(func() { cancelled.Add(1) })
						_ = c.Snapshot()
						_ = c.Queued()
						_ = c.AuthorizeBatch(0, 0)
						done()
					}()
				}
				wg.Wait()
			case 7:
				st := c.Snapshot()
				allowed := st.Mode == skydive.ModeAutopilot && st.Phase == skydive.PhaseRunning
				allowed = allowed && !st.Revoked && !st.HumanPreempted && st.LeaseEpoch > 0 && st.ApprovalRevision > 0
				err := c.AuthorizeBatch(st.LeaseEpoch, st.ApprovalRevision)
				if allowed != (err == nil) {
					t.Fatalf("authorize mismatch: allowed=%v err=%v state=%+v", allowed, err, st)
				}
			}

			st := c.Snapshot()
			if st.Generation < generation {
				t.Fatalf("generation moved backwards: %d < %d", st.Generation, generation)
			}
			if st.Queued > 0 && (st.Mode != skydive.ModeAutopilot || st.Phase != skydive.PhaseRunning || st.Revoked || st.HumanPreempted) {
				t.Fatalf("queued instructions outside running autopilot: %+v", st)
			}
			if st.Mode != skydive.ModeAutopilot {
				lease, approval := st.LeaseEpoch, st.ApprovalRevision
				if lease <= 0 {
					lease = 1
				}
				if approval <= 0 {
					approval = 1
				}
				if err := c.AuthorizeBatch(lease, approval); err == nil {
					t.Fatalf("non-autopilot state authorized a batch: %+v", st)
				}
			}
			if st.HumanPreempted || st.Mode == skydive.ModeEmergencyStop || st.Phase == skydive.PhaseStopped || st.Phase == skydive.PhasePaused {
				if st.Queued != 0 {
					t.Fatalf("latched state kept queued work: %+v", st)
				}
				if c.Queue("late") {
					t.Fatalf("latched state accepted queued work: %+v", st)
				}
			}
			if st.Mode == skydive.ModeEmergencyStop || st.Phase == skydive.PhaseStopped {
				if err := c.GrantLease(maxEpoch+1, 1); err == nil {
					t.Fatalf("stopped state granted a lease")
				}
			}
		}
		_ = cancelled.Load()
	})
}
