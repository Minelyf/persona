package schedule

import (
	"context"
	"strings"
)

// originsSettingsKey and originTaskKind mirror conversation/origins.Key and conversationhistory.OriginTask. The
// schedule package cannot import those packages because conversationhistory's tests import schedule, which creates a
// test import cycle.
const (
	originsSettingsKey = "assistant.origins"
	originTaskKind     = "task"
)

type persistedOriginRecord struct {
	MachineID string `json:"machine_id"`
	Origin    string `json:"origin"`
	Ref       string `json:"ref"`
	By        string `json:"by"`
	Ext       string `json:"ext"`
	Visitor   bool   `json:"visitor"`
	DM        string `json:"dm"`
}

// TaskOriginForRun resolves the immutable conversation that created the schedule task whose run session is self.
func (c *Component) TaskOriginForRun(ctx context.Context, machine, self string) (originMachine, originSession string, ok bool) {
	_, originMachine, originSession, ok = c.taskOriginClaim(ctx, machine, self)
	return originMachine, originSession, ok
}

// VerifiedRunTaskFor reports whether self is a server-verified run session of the named schedule task.
func (c *Component) VerifiedRunTaskFor(ctx context.Context, machine, self, taskID string) bool {
	gotID, _, _, ok := c.taskOriginClaim(ctx, machine, self)
	return ok && gotID == taskID
}

func (c *Component) taskOriginClaim(ctx context.Context, machine, self string) (taskID, originMachine, originSession string, ok bool) {
	machine = strings.TrimSpace(machine)
	self = strings.TrimSpace(self)
	if machine == "" || self == "" {
		return "", "", "", false
	}
	tasks, runs, _, err := c.PeekSchedule(ctx)
	if err != nil {
		return "", "", "", false
	}
	if runs == nil {
		st := c.host.Store()
		if st == nil {
			return "", "", "", false
		}
		if found, readErr := st.Setting(ctx, RunsKey, &runs); readErr != nil {
			return "", "", "", false
		} else if !found {
			runs = nil
		}
	}

	var task *Task
	runOrigins := map[[2]string]struct{}{}
	for i := range tasks {
		candidate := &tasks[i]
		claimsRun := candidate.RunSessionID == self &&
			(candidate.RunMachineID == "" || candidate.RunMachineID == machine)
		for _, run := range runs {
			if run.RefID != candidate.ID || run.SessionID != self {
				continue
			}
			if run.MachineID != "" && run.MachineID != machine {
				continue
			}
			claimsRun = true
			if run.OriginMachineID != "" && run.OriginSessionID != "" && run.OriginSessionID != self {
				runOrigins[[2]string{run.OriginMachineID, run.OriginSessionID}] = struct{}{}
			}
		}
		if !claimsRun {
			continue
		}
		if task != nil && task.ID != candidate.ID {
			return "", "", "", false
		}
		task = candidate
	}
	if task == nil || task.Visitor || task.DMVisitor != "" {
		return "", "", "", false
	}

	store := c.host.Store()
	if store == nil {
		return "", "", "", false
	}
	var ledger map[string]persistedOriginRecord
	if found, readErr := store.Setting(ctx, originsSettingsKey, &ledger); readErr != nil || !found {
		return "", "", "", false
	}
	record, ok := ledger[self]
	if !ok || record.Origin != originTaskKind || record.By != "start" || record.Ext != "" ||
		record.Ref != task.ID || record.Visitor || record.DM != "" || record.MachineID != machine {
		return "", "", "", false
	}

	originMachine, originSession = task.OriginMachineID, task.OriginSessionID
	if originMachine != "" || originSession != "" {
		if originMachine == "" || originSession == "" {
			return "", "", "", false
		}
		return task.ID, originMachine, originSession, true
	}

	switch len(runOrigins) {
	case 1:
		for pair := range runOrigins {
			originMachine, originSession = pair[0], pair[1]
		}
		if originMachine == "" || originSession == "" {
			return "", "", "", false
		}
	default:
		// No run-history origin, or conflicting records: use the legacy source only when it is a different session.
		if len(runOrigins) != 0 || task.SessionID == "" || task.SessionID == self || task.MachineID == "" {
			return "", "", "", false
		}
		originMachine, originSession = task.MachineID, task.SessionID
	}
	if originMachine == "" || originSession == "" {
		return "", "", "", false
	}
	return task.ID, originMachine, originSession, true
}
