package supervisequeue

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/proto"
)

type outageModels struct {
	health    func(context.Context, string, string) (models.LauncherHealth, bool)
	pick, pin string
}

func (m outageModels) LauncherHealth(ctx context.Context, machine, launcher string) (models.LauncherHealth, bool) {
	return m.health(ctx, machine, launcher)
}
func (m outageModels) ReadModelPick(context.Context, string, string) (models.ModelPick, bool, error) {
	return models.ModelPick{Launcher: m.pick}, m.pick != "", nil
}
func (m outageModels) DirectionPinLauncher(context.Context, string) (string, string, string, bool) {
	return m.pin, "", "", m.pin != ""
}

func TestConfirmedLeadOutage(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	row := proto.Session{SessionID: "lead", MachineID: "home", Launcher: "primary", Model: "one",
		Status: proto.StatusDone, UpdatedAt: at, TurnError: "HTTP 503 Service Unavailable",
		TurnErrorKind: proto.TurnErrorTransient, TurnErrorCode: proto.TurnErrorUpstreamUnavailable}
	row.SetExecutionMachineID("worker")
	h := models.LauncherHealth{Machine: "worker", Launcher: "primary", Model: "one",
		CheckedAt: at, Kind: models.ErrKindUpstream, State: models.HealthFailing}
	for _, tc := range []struct {
		name   string
		change func(*proto.Session, *models.LauncherHealth)
	}{
		{"working", func(r *proto.Session, _ *models.LauncherHealth) { r.Status = proto.StatusWorking }},
		{"starting", func(r *proto.Session, _ *models.LauncherHealth) { r.Starting = true }},
		{"text only", func(r *proto.Session, _ *models.LauncherHealth) { r.TurnErrorCode = "" }},
		{"other status", func(r *proto.Session, _ *models.LauncherHealth) { r.TurnError = "HTTP 502 Bad Gateway" }},
		{"unrelated number", func(r *proto.Session, _ *models.LauncherHealth) { r.TurnError = "stream ID 503" }},
		{"capacity", func(r *proto.Session, _ *models.LauncherHealth) { r.TurnErrorCode = proto.TurnErrorCapacityUnavailable }},
		{"owner action", func(r *proto.Session, _ *models.LauncherHealth) { r.TurnErrorKind = proto.TurnErrorUser }},
		{"backup pick", func(r *proto.Session, _ *models.LauncherHealth) { r.ModelPick = &proto.ModelPick{Launcher: "backup"} }},
		{"other machine", func(_ *proto.Session, h *models.LauncherHealth) { h.Machine = "home" }},
		{"other launcher", func(_ *proto.Session, h *models.LauncherHealth) { h.Launcher = "backup" }},
		{"other model", func(_ *proto.Session, h *models.LauncherHealth) { h.Model = "two" }},
		{"other fault", func(_ *proto.Session, h *models.LauncherHealth) { h.Kind = models.ErrKindTimeout }},
		{"unknown state", func(_ *proto.Session, h *models.LauncherHealth) { h.State = "unknown" }},
		{"recovered", func(_ *proto.Session, h *models.LauncherHealth) { h.State = models.HealthOK }},
		{"other account", func(_ *proto.Session, h *models.LauncherHealth) { h.QuotaScope = "other" }},
		{"before turn", func(_ *proto.Session, h *models.LauncherHealth) { h.CheckedAt = at.Add(-time.Second) }},
		{"stale", func(r *proto.Session, h *models.LauncherHealth) {
			h.CheckedAt = now.Add(-models.HealthStale)
			r.UpdatedAt = h.CheckedAt
		}},
		{"future", func(_ *proto.Session, h *models.LauncherHealth) { h.CheckedAt = now.Add(time.Minute) }},
		{"saved backup", nil}, {"pinned backup", nil}, {"unknown health", nil}, {"switch", nil}, {"confirmed", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, record := row, h
			if tc.change != nil {
				tc.change(&r, &record)
			}
			health := func(_ context.Context, machine, launcher string) (models.LauncherHealth, bool) {
				if machine != "worker" || launcher != "primary" {
					t.Fatalf("health target %s/%s", machine, launcher)
				}
				return record, tc.name != "unknown health"
			}
			fallback := func(_ context.Context, machine, id string) (bool, uint64) {
				if machine != "home" || id != "lead" {
					t.Fatalf("switch target %s/%s", machine, id)
				}
				return tc.name == "switch", 7
			}
			m := outageModels{health: health}
			switch tc.name {
			case "saved backup":
				m.pick = "backup"
			case "pinned backup":
				m.pin = "backup"
			}
			outage := ConfirmedLeadOutage(t.Context(), "home", &r, now, m, fallback)
			if outage.Held() != (tc.name == "confirmed") {
				t.Fatalf("held = %v", outage.Held())
			}
		})
	}
}

func TestLeadOutageEscalation(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	const wait = 30 * time.Minute
	row := proto.Session{SessionID: "lead", Status: proto.StatusIdle, TurnErrorCode: proto.TurnErrorUpstreamUnavailable}
	outage := LeadOutage{target: outageTarget{machine: "home", launcher: "primary"}, since: base, revision: 7}
	var holds HoldCallbacks
	check := func(o LeadOutage, queued, now time.Time, want bool) {
		t.Helper()
		rev, ready := holds.CheckSupervisorEscalation(t.Context(), "home", &row, o, queued, now, wait, nil)
		if ready != want || ready && rev != o.revision {
			t.Fatalf("at %v got ready=%v revision=%d, want ready=%v revision=%d", now, ready, rev, want, o.revision)
		}
	}
	old := base.Add(-time.Hour)
	check(outage, old, base, false)
	check(outage, old, base.Add(wait-time.Second), false)
	// A repeated failed health check must not restart the wait.
	refreshed := outage
	refreshed.since, refreshed.revision = base.Add(20*time.Minute), 8
	check(refreshed, old, base.Add(wait), true)
	check(refreshed, base.Add(time.Minute), base.Add(wait), false)
	// A healthy observation, a pending fallback or unknown health breaks continuity.
	check(LeadOutage{}, old, base.Add(31*time.Minute), false)
	check(outage, old, base.Add(32*time.Minute), false)
	check(outage, old, base.Add(62*time.Minute), true)
	// A different target has its own wait even without an intervening healthy row.
	backup := outage
	backup.target.launcher, backup.since = "backup", base.Add(63*time.Minute)
	check(backup, old, backup.since, false)
	check(backup, old, backup.since.Add(wait), true)
	if got := EscalationDetail("lead", wait, "failed", "private task", true, "decide"); got != "decide" {
		t.Fatalf("private escalation detail = %q", got)
	}
}
