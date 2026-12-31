package supervisequeue

import (
	"cmp"
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/modelretry/httpstatus"
	"github.com/nwverse/persona/server/internal/proto"
)

// LeadOutage is a stopped lead with corroborating launcher health and no
// fallback in flight. Its zero value leaves delivery unchanged.
type LeadOutage struct {
	target   outageTarget
	since    time.Time
	revision uint64
}

type outageTarget struct {
	machine, launcher, model, scope string
}

func (o LeadOutage) Held() bool { return !o.since.IsZero() }

type leadModels interface {
	LauncherHealth(context.Context, string, string) (models.LauncherHealth, bool)
	ReadModelPick(context.Context, string, string) (models.ModelPick, bool, error)
	DirectionPinLauncher(context.Context, string) (string, string, string, bool)
}

// ConfirmedLeadOutage checks the execution computer's health. The switch
// belongs to the logical conversation on its home computer.
func ConfirmedLeadOutage(ctx context.Context, home string, row *proto.Session, now time.Time,
	m leadModels,
	fallback func(context.Context, string, string) (bool, uint64)) LeadOutage {
	if row == nil || row.Starting || (row.Status != proto.StatusDone && row.Status != proto.StatusIdle) ||
		row.TurnErrorCode != proto.TurnErrorUpstreamUnavailable ||
		(row.TurnErrorKind != "" && row.TurnErrorKind != proto.TurnErrorTransient) ||
		!httpstatus.Has(row.TurnError, "503") || row.UpdatedAt.IsZero() || row.UpdatedAt.After(now) ||
		home == "" || (row.MachineID != "" && row.MachineID != home) || row.SessionID == "" || row.Launcher == "" || row.OffLauncher || row.LogicalPlaceholder {
		return LeadOutage{}
	}
	model := row.Model
	if row.RequestedModel != nil {
		model = cmp.Or(*row.RequestedModel, model)
	}
	matches := func(launcher, selected string) bool {
		return launcher == row.Launcher && (selected == "" || proto.SameLauncherModel(model, selected))
	}
	if p := row.ModelPick; p != nil && !matches(p.Launcher, p.Model) {
		return LeadOutage{}
	}
	machine := cmp.Or(string(row.ExecutionMachineID()), home)
	h, known := m.LauncherHealth(ctx, machine, row.Launcher)
	if !known || h.Machine != machine || h.Launcher != row.Launcher || h.Kind != models.ErrKindUpstream ||
		(h.Model != "" && !proto.SameLauncherModel(model, h.Model)) ||
		(h.QuotaScope != "" && h.QuotaScope != row.QuotaScope()) ||
		h.CheckedAt.Before(row.UpdatedAt) || h.CheckedAt.After(now) || now.Sub(h.CheckedAt) >= models.HealthStale {
		return LeadOutage{}
	}
	// Upstream health has no quota reset. Apply its validity window at the
	// caller's clock and accept only known unusable states.
	switch h.State {
	case models.HealthFailing, models.HealthRepairing, models.HealthBlocked:
	default:
		return LeadOutage{}
	}
	// A saved pick or direction pin can change before the next session list.
	pick, kept, err := m.ReadModelPick(ctx, home, row.SessionID)
	if err != nil || kept && !matches(pick.Launcher, pick.Model) {
		return LeadOutage{}
	}
	if !kept {
		if launcher, selected, _, pinned := m.DirectionPinLauncher(ctx, row.SessionID); pinned && !matches(launcher, selected) {
			return LeadOutage{}
		}
	}
	pending, rev := fallback(ctx, home, row.SessionID)
	if pending {
		return LeadOutage{}
	}
	return LeadOutage{outageTarget{machine, row.Launcher, model, row.QuotaScope()}, h.CheckedAt, rev}
}

// CheckSupervisorEscalation keeps the original quota policy and switch guard.
// A 503 wait starts with the confirming health observation, even for an older decision.
func (c *HoldCallbacks) CheckSupervisorEscalation(ctx context.Context, machine string, row *proto.Session, outage LeadOutage,
	queuedAt, now time.Time, after time.Duration, fallback func(context.Context, string, string) (bool, uint64)) (uint64, bool) {
	if outage.Held() {
		since := c.observeHold(row.SessionID, outage.target, outage.since, now)
		return outage.revision, now.Sub(UsageLimitWaitStart(queuedAt, since)) >= after
	}
	if !c.CheckUsageLimitEscalation(row.SessionID, row, queuedAt, now, after) {
		return 0, false
	}
	pending, rev := fallback(ctx, machine, row.SessionID)
	return rev, !pending
}
