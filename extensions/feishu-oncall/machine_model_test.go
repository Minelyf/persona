package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// The oracle knows only operator choices, connectivity and acknowledgments.
// Changing a preference cannot transfer a pending run. A durable acknowledgment
// precludes another delivery even if the receipt transaction needs repair.
type handoffModel struct {
	selected, target string
	online           bool
	phase            string // waiting, acknowledged, dispatched, cancelled
}

func (m handoffModel) step(action string) handoffModel {
	switch action {
	case "select":
		m.selected = "standby"
		return m
	case "restart":
		return m
	case "connect":
		m.online = true
		return m
	case "disconnect":
		m.online = false
		return m
	}
	if m.phase == "acknowledged" && (action == "tick" || action == "duplicate") {
		m.phase = "dispatched"
	}
	if m.phase != "waiting" {
		return m
	}
	switch action {
	case "cancel":
		m.phase = "cancelled"
		return m
	case "move":
		m.target = m.selected
	case "retry", "tick", "duplicate", "receipt-fault":
	default:
		panic("unknown handoff action: " + action)
	}
	if m.online && m.selected == m.target {
		m.phase = "dispatched"
		if action == "receipt-fault" {
			m.phase = "acknowledged"
		}
	}
	return m
}

// Insert a crash at every boundary of each route and resolution, including
// after a failed receipt commit. Always replay callbacks after resolution.
func TestDiagnosticHandoffModel(t *testing.T) {
	for _, direct := range []bool{false, true} {
		reached := map[string]bool{}
		for _, route := range [][]string{
			nil,
			{"select", "tick", "move"},
			{"select", "connect", "duplicate", "disconnect"},
		} {
			for _, resolution := range []string{"retry", "tick", "duplicate", "cancel", "receipt-fault"} {
				path := append(append([]string{}, route...), "connect", resolution)
				for cut := 0; cut <= len(path); cut++ {
					steps := append([]string{}, path[:cut]...)
					steps = append(steps, "restart")
					steps = append(steps, path[cut:]...)
					steps = append(steps, "move", "tick", "duplicate", "cancel", "retry", "duplicate")
					t.Run(fmt.Sprintf("direct=%t/%s", direct, strings.Join(steps[:len(path)+1], "-")), func(t *testing.T) {
						checkDiagnosticHandoff(t, direct, steps, reached)
					})
				}
			}
		}
		for _, edge := range []string{
			"waiting/restart/waiting", "waiting/move/waiting", "waiting/move/dispatched",
			"waiting/duplicate/waiting", "waiting/retry/waiting", "waiting/tick/waiting",
			"waiting/cancel/cancelled", "cancelled/restart/cancelled", "cancelled/duplicate/cancelled",
			"waiting/retry/dispatched", "waiting/duplicate/dispatched", "waiting/tick/dispatched",
			"waiting/receipt-fault/acknowledged", "acknowledged/restart/acknowledged", "acknowledged/tick/dispatched",
			"dispatched/restart/dispatched", "dispatched/duplicate/dispatched",
		} {
			if !reached[edge] {
				t.Errorf("direct=%t: unexercised transition %s", direct, edge)
			}
		}
	}
}

func checkDiagnosticHandoff(t *testing.T, direct bool, steps []string, reached map[string]bool) {
	a, sender := workflowFixture(t)
	ctx := context.Background()
	now := time.Now()
	online := false
	b := a.bot
	b.cfg.Machines = []string{"primary"}
	b.nowFn = func() time.Time { return now }
	b.nodeCall = func(_ context.Context, m wire.HubMachineID, method string, _ any, out any) error {
		if string(m) != b.cfg.machine() || method != "reader.status" {
			t.Fatalf("unexpected probe %s on %s", method, m)
		}
		out.(*readerStatus).Ready = online
		return nil
	}
	const key = "dispatch:msg:om_retry"
	req := oncallDispatchReq{ChatID: "oc_demo", ThreadID: "omt_retry", MessageID: "om_retry", Text: "Test request", TriggerType: silentAlertRun, SkipPersonaEvent: &direct}
	first, err := b.DispatchExternalTrigger(ctx, req)
	if err != nil || first == nil || first.Status != "waiting_machine" || first.RunID == "" || first.CaseID == "" {
		t.Fatalf("initial dispatch: %+v, %v", first, err)
	}
	model := handoffModel{selected: "primary", target: "primary", phase: "waiting"}
	check := func() {
		t.Helper()
		s := b.store
		route, err := s.route(first.RunID)
		if err != nil || route.key != key || route.machine != model.target || route.waiting != (model.phase == "waiting") {
			t.Fatalf("route %+v vs model %+v: %v", route, model, err)
		}
		done, rec, err := s.intakeStatus(key)
		terminal := model.phase == "cancelled" || model.phase == "dispatched"
		if err != nil || done != terminal || rec.Confirmed != (model.phase == "acknowledged") ||
			(!terminal && (rec.RunID != first.RunID || rec.CaseID != first.CaseID)) || (terminal && rec.RunID != "") {
			t.Fatalf("unexpected receipt for %+v: done=%t, queued=%+v, err=%v", model, done, rec, err)
		}
		wantJob, wantRun, wantEvents := "pending", "running", 0
		switch model.phase {
		case "cancelled":
			wantJob, wantRun = "cancelled", "cancelled"
		case "dispatched":
			wantJob, wantEvents = "dispatched", 1
		case "acknowledged":
			wantEvents = 1
		}
		job, err := s.GetPersonaJobByRun(first.RunID)
		if err != nil || job == nil || job.CaseID != first.CaseID || job.Status != wantJob {
			t.Fatalf("job under %+v: %+v, %v", model, job, err)
		}
		runs, err := s.ListRuns(first.CaseID, 2)
		if err != nil || len(runs) != 1 || runs[0].ID != first.RunID || runs[0].Status != wantRun {
			t.Fatalf("runs under %+v: %+v, %v", model, runs, err)
		}
		if len(sender.events) != wantEvents || wantEvents == 1 && (!strings.Contains(sender.events[0].Body, first.RunID) || !strings.Contains(sender.events[0].Body, model.target)) {
			t.Fatalf("expected %d deliveries for %+v, got %+v", wantEvents, model, sender.events)
		}
	}
	check()
	for i, action := range steps {
		t.Logf("step %d: %s from %+v", i, action, model)
		before := model
		model = model.step(action)
		switch action {
		case "select":
			b.cfg.Machines = []string{"standby"}
		case "connect":
			online = true
		case "disconnect":
			online = false
		case "restart":
			// Lose the process after taking a retry lease, before the wake-up.
			now = now.Add(time.Minute)
			keys, err := b.store.dueIntake(now)
			pending := model.phase == "waiting" || model.phase == "acknowledged"
			if err != nil || pending && (len(keys) != 1 || keys[0] != key) || !pending && len(keys) != 0 {
				t.Fatalf("unexpected retry leases for %+v: %v, %v", model, keys, err)
			}
			b.Stop()
			if err := b.store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err := openOncallStore(b.cfg.DBPath())
			if err != nil {
				t.Fatal(err)
			}
			next := newFeishuBot(store, b.cfg, sender)
			next.nodeCall, next.nowFn, next.customLarkAPI = b.nodeCall, b.nowFn, b.customLarkAPI
			a.store, a.bot, b = store, next, next
			b.retryPendingIntake(ctx) // lease has not expired
		case "tick", "receipt-fault":
			if action == "receipt-fault" {
				if _, err := b.store.db.Exec("CREATE TRIGGER fail_ack BEFORE INSERT ON processed_events BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
					t.Fatal(err)
				}
			}
			now = now.Add(time.Minute)
			b.retryPendingIntake(ctx)
			if action == "receipt-fault" {
				if _, err := b.store.db.Exec("DROP TRIGGER fail_ack"); err != nil {
					t.Fatal(err)
				}
			}
		case "duplicate":
			result, err := b.DispatchExternalTrigger(ctx, req)
			dedup := before.phase == "dispatched" || before.phase == "cancelled"
			if err != nil || result == nil || result.CaseID != first.CaseID || result.Deduped != dedup || (!dedup && result.RunID != first.RunID) {
				t.Fatalf("replayed trigger: %+v, %v", result, err)
			}
		case "cancel", "move", "retry":
			err := b.controlRound(ctx, first.CaseID, first.RunID, action)
			if (err == nil) != (before.phase == "waiting") {
				t.Fatalf("unexpected %s result in %s: %v", action, before.phase, err)
			}
		}
		check()
		reached[before.phase+"/"+action+"/"+model.phase] = true
	}
}
