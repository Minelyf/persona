package skydive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

func validBatch(lease, approval int64) proto.ControlBatch {
	return proto.ControlBatch{
		ApprovalRevision: approval,
		LeaseEpoch:       lease,
		TreeRevision:     1,
		TotalTimeoutMS:   5000,
		Steps: []proto.ControlBatchStep{
			{Kind: proto.ControlBatchKindFind, ID: "ok", Role: "AXButton", Title: "Continue"},
			{Kind: proto.ControlBatchKindAct, Action: &proto.PersonaControlAction{Op: "click", Ref: "$ok"}},
		},
	}
}

type fakeHost struct {
	mu        sync.Mutex
	capable   bool
	calls     int
	outcome   BatchOutcome
	err       error
	block     bool
	started   chan struct{}
	unblock   chan struct{}
	cancelled atomic.Int32
}

func (f *fakeHost) SkydiveCapable(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capable
}

func (f *fakeHost) RunControlBatch(ctx context.Context, machine, session, conversation, app string, batch proto.ControlBatch) (BatchOutcome, error) {
	f.mu.Lock()
	f.calls++
	block := f.block
	started := f.started
	unblock := f.unblock
	outcome, err := f.outcome, f.err
	f.mu.Unlock()
	if block {
		close(started)
		select {
		case <-unblock:
		case <-ctx.Done():
			f.cancelled.Add(1)
			return BatchOutcome{}, ctx.Err()
		}
	}
	return outcome, err
}

func TestValidateBatchProtectedAppAndSecretBoundary(t *testing.T) {
	if err := ValidateBatch("", validBatch(1, 1)); err != nil {
		t.Fatalf("valid batch refused: %v", err)
	}
	// System Settings is a protected app in the repository's protected app policy.
	err := ValidateBatch("System Settings", validBatch(1, 1))
	var se *skydivecore.Error
	if !errors.As(err, &se) || se.Code != skydivecore.CodeProtectedApp {
		t.Fatalf("protected app = %v, want protected_app", err)
	}
	secret := validBatch(1, 1)
	secret.Steps = []proto.ControlBatchStep{{Kind: proto.ControlBatchKindFind, Query: "op://vault/item/password"}}
	if err := ValidateBatch("", secret); !errors.As(err, &se) || se.Code != skydivecore.CodeSecretPlaintext {
		t.Fatalf("secret plaintext = %v, want secret_plaintext_refused", err)
	}
	bad := validBatch(1, 1)
	bad.ApprovalRevision = 0
	if err := ValidateBatch("", bad); !errors.As(err, &se) || se.Code != skydivecore.CodeBatchInvalid {
		t.Fatalf("invalid batch = %v, want batch_invalid", err)
	}
}

func TestRunBatchRequiresCapabilityAndMatchingLease(t *testing.T) {
	host := &fakeHost{capable: true, outcome: BatchOutcome{Receipt: proto.ControlBatchReceipt{OK: true, Executed: 2}}}
	svc := NewService(host)
	if _, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(2, 1)); err == nil {
		t.Fatal("batch without an active lease must fail closed")
	}
	if err := svc.Controller("mac-1").GrantLease(2, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMode("mac-1", skydivecore.ModeAutopilot, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
	out, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(2, 1))
	if err != nil {
		t.Fatalf("RunBatch: %v", err)
	}
	if !out.Receipt.OK || host.calls != 1 {
		t.Fatalf("outcome = %+v, calls = %d", out, host.calls)
	}
	host.mu.Lock()
	host.capable = false
	host.mu.Unlock()
	if _, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(2, 1)); err == nil {
		t.Fatal("missing persona_skydive_v1 capability must fail closed")
	}
}

func TestEmergencyStopCancelsInFlightBatchImmediately(t *testing.T) {
	host := &fakeHost{capable: true, block: true, started: make(chan struct{}), unblock: make(chan struct{})}
	svc := NewService(host)
	if err := svc.Controller("mac-1").GrantLease(3, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMode("mac-1", skydivecore.ModeAutopilot, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(3, 2))
		done <- err
	}()
	<-host.started
	report := svc.EmergencyStop("mac-1", "owner stop")
	if report.Cancelled != 1 {
		t.Fatalf("cancelled = %d, want 1", report.Cancelled)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("in-flight batch must be cancelled by emergency stop")
		}
	case <-time.After(time.Second):
		t.Fatal("in-flight batch was not cancelled")
	}
	if host.cancelled.Load() != 1 {
		t.Fatalf("host saw %d cancellations", host.cancelled.Load())
	}
	st := svc.Controller("mac-1").Snapshot()
	if st.Mode != skydivecore.ModeEmergencyStop || st.Phase != skydivecore.PhaseStopped || !st.Revoked {
		t.Fatalf("state = %+v", st)
	}
	if _, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(3, 2)); err == nil {
		t.Fatal("stopped controller accepted a batch")
	}
}

func TestHumanPreemptedOutcomeDowngradesAutopilot(t *testing.T) {
	host := &fakeHost{capable: true, outcome: BatchOutcome{Code: skydivecore.CodeHumanPreempted, Reason: "human input", HumanEpoch: 9}}
	svc := NewService(host)
	if err := svc.Controller("mac-1").GrantLease(4, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMode("mac-1", skydivecore.ModeAutopilot, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
	if !svc.Controller("mac-1").Queue("later click") {
		t.Fatal("autopilot should queue")
	}
	_, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(4, 2))
	var se *skydivecore.Error
	if !errors.As(err, &se) || se.Code != skydivecore.CodeHumanPreempted {
		t.Fatalf("err = %v, want human_preempted", err)
	}
	st := svc.Controller("mac-1").Snapshot()
	if st.Mode != skydivecore.ModeCopilot || st.Phase != skydivecore.PhasePaused || !st.HumanPreempted || st.Queued != 0 || st.HumanEpoch != 9 {
		t.Fatalf("state = %+v", st)
	}
}

func TestStateReadDoesNotGrowControllersAndRejectsBadMachine(t *testing.T) {
	host := &fakeHost{capable: false}
	svc := NewService(host)
	st, available := svc.State("unknown-machine")
	if st.Mode != skydivecore.ModeCopilot || st.Phase != skydivecore.PhaseRunning || available {
		t.Fatalf("default state = %+v available=%v", st, available)
	}
	if _, _ = svc.State("unknown-machine"); len(svc.controllers) != 0 {
		t.Fatalf("read-only state created %d controller entries", len(svc.controllers))
	}
	mux := http.NewServeMux()
	RegisterRoutes(mux, svc)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/skydive/state?machine=bad%2Fname", nil},
		{http.MethodGet, "/api/v1/skydive/state?machine=" + strings.Repeat("a", 129), nil},
		{http.MethodPost, "/api/v1/skydive/mode", map[string]any{"machine": "bad machine", "mode": "copilot"}},
		{http.MethodPost, "/api/v1/skydive/emergency-stop", map[string]any{"machine": "../escape"}},
		{http.MethodPost, "/api/v1/skydive/reset", map[string]any{"machine": ""}},
		{http.MethodPost, "/api/v1/machines/bad%2Fname/skydive/batch", map[string]any{"batch": validBatch(1, 1)}},
	} {
		var buf bytes.Buffer
		if tc.body != nil {
			if err := json.NewEncoder(&buf).Encode(tc.body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(tc.method, tc.path, &buf)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s %s = %d %s, want 400", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if len(svc.controllers) != 0 {
		t.Fatalf("rejected requests created %d controller entries", len(svc.controllers))
	}
}

func TestHTTPRoutes(t *testing.T) {
	host := &fakeHost{capable: true, outcome: BatchOutcome{Receipt: proto.ControlBatchReceipt{OK: true, Executed: 2}}}
	svc := NewService(host)
	mux := http.NewServeMux()
	RegisterRoutes(mux, svc)

	do := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if code, _ := do(http.MethodGet, "/api/v1/skydive/state", nil); code != http.StatusBadRequest {
		t.Fatalf("state without machine = %d", code)
	}
	code, out := do(http.MethodGet, "/api/v1/skydive/state?machine=mac-1", nil)
	if code != http.StatusOK || out["available"] != true {
		t.Fatalf("state = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/skydive/mode", map[string]any{"machine": "mac-1", "mode": "autopilot", "lease_epoch": 5, "approval_revision": 2})
	if code != http.StatusOK {
		t.Fatalf("mode autopilot = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/machines/mac-1/skydive/batch", map[string]any{
		"session": "s", "conversation": "c", "batch": validBatch(5, 2),
	})
	if code != http.StatusOK {
		t.Fatalf("batch = %d %v", code, out)
	}
	// Unknown "secrets" field is refused fail-closed.
	code, _ = do(http.MethodPost, "/api/v1/machines/mac-1/skydive/batch", map[string]any{
		"session": "s", "conversation": "c", "batch": validBatch(5, 2), "secrets": []any{map[string]any{"ref": "op://x"}},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("batch with secrets = %d, want 400", code)
	}
	code, out = do(http.MethodPost, "/api/v1/skydive/emergency-stop", map[string]any{"machine": "mac-1", "reason": "owner"})
	if code != http.StatusOK {
		t.Fatalf("emergency stop = %d %v", code, out)
	}
	code, out = do(http.MethodGet, "/api/v1/skydive/state?machine=mac-1", nil)
	st, _ := out["state"].(map[string]any)
	if code != http.StatusOK || st["mode"] != "emergency_stop" || st["phase"] != "stopped" {
		t.Fatalf("state after stop = %d %v", code, out)
	}
	// Batch after stop is refused fail-closed.
	code, out = do(http.MethodPost, "/api/v1/machines/mac-1/skydive/batch", map[string]any{
		"session": "s", "conversation": "c", "batch": validBatch(5, 2),
	})
	if code != http.StatusConflict || out["code"] != "skydive_stopped" {
		t.Fatalf("batch after stop = %d %v", code, out)
	}
	// Owner reset clears the emergency stop latch back to running co-pilot with a new generation and no lease.
	code, out = do(http.MethodPost, "/api/v1/skydive/reset", map[string]any{"machine": "mac-1", "reason": "owner reset"})
	if code != http.StatusOK {
		t.Fatalf("reset = %d %v", code, out)
	}
	st, _ = out["state"].(map[string]any)
	if st["mode"] != "copilot" || st["phase"] != "running" || st["generation"] != float64(1) || st["revoked_lease"] != nil {
		t.Fatalf("state after reset = %d %v", code, out)
	}
	// The old batch cannot replay after reset: co-pilot refuses it before any lease check.
	code, out = do(http.MethodPost, "/api/v1/machines/mac-1/skydive/batch", map[string]any{
		"session": "s", "conversation": "c", "batch": validBatch(5, 2),
	})
	if code != http.StatusBadRequest || out["code"] != "invalid_mode" {
		t.Fatalf("old batch after reset = %d %v", code, out)
	}
	// Autopilot requires a fresh lease, and the old lease epoch is refused.
	code, out = do(http.MethodPost, "/api/v1/skydive/mode", map[string]any{"machine": "mac-1", "mode": "autopilot"})
	if code != http.StatusBadRequest || out["code"] != "lease_required" {
		t.Fatalf("autopilot after reset without lease = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/skydive/mode", map[string]any{"machine": "mac-1", "mode": "autopilot", "lease_epoch": 5, "approval_revision": 2})
	if code != http.StatusConflict || out["code"] != "stale_lease_epoch" {
		t.Fatalf("autopilot with old lease after reset = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/skydive/mode", map[string]any{"machine": "mac-1", "mode": "autopilot", "lease_epoch": 6, "approval_revision": 2})
	if code != http.StatusOK {
		t.Fatalf("autopilot with new lease after reset = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/machines/mac-1/skydive/batch", map[string]any{
		"session": "s", "conversation": "c", "batch": validBatch(5, 2),
	})
	if code != http.StatusConflict || out["code"] != "stale_lease_epoch" {
		t.Fatalf("old batch after new lease = %d %v", code, out)
	}
	if code, _ := do(http.MethodPost, "/api/v1/skydive/reset", map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("reset without machine = %d, want 400", code)
	}
}

func TestResetAfterHumanPreemptionReturnsToCopilot(t *testing.T) {
	host := &fakeHost{capable: true, outcome: BatchOutcome{Code: skydivecore.CodeHumanPreempted, Reason: "human input", HumanEpoch: 4}}
	svc := NewService(host)
	if err := svc.Controller("mac-1").GrantLease(4, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMode("mac-1", skydivecore.ModeAutopilot, 0, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunBatch(context.Background(), "mac-1", "s", "c", "", validBatch(4, 2)); err == nil {
		t.Fatal("human preemption must refuse the batch")
	}
	st := svc.Reset("mac-1")
	if st.Mode != skydivecore.ModeCopilot || st.Phase != skydivecore.PhaseRunning || st.HumanPreempted || st.Revoked || st.Generation != 1 || st.HumanEpoch != 4 {
		t.Fatalf("reset state = %+v", st)
	}
	if err := svc.AuthorizeBatch("mac-1", validBatch(4, 2)); err == nil {
		t.Fatal("old batch bindings must be stale after reset")
	}
}
