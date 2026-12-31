package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
)

// CompactStartsAsMain reports whether a start the manager may not decide
// for (a cold compaction, lost-task recovery) starts id as the main
// conversation. The manager's own answer (one with origin_known) decides, and
// its word that the conversation is not the main one forgets what is kept for
// it. Without one (no answer, or an empty one such as a refusal's), the stored
// state's mark, or a write boundary kept for its replacement
// (launchWritePolicy), which only the main conversation's process leaves, in
// memory or in the record of protected starts (write_boundary_starts.go), says
// it is: otherwise the start would leave the main conversation's write boundary
// out.
func CompactStartsAsMain(stored, isMain, originKnown, answered, kept bool) (main, forget bool) {
	if answered && originKnown {
		return isMain, !isMain
	}
	return stored || isMain || kept, false
}

// W122CompactCommand builds the compact command from configured
// instructions, falling back to the bare /compact command.
func W122CompactCommand(instructions string) string {
	if instructions == "" {
		return "/compact"
	}
	return "/compact " + instructions
}

// W122CompactGenerationMatches reports whether the process generation started
// at startedAt. A zero process generation (a replacement that never ran a
// compaction) never matches a real record start.
func W122CompactGenerationMatches(startedAt, current time.Time) bool {
	if startedAt.IsZero() {
		return false
	}
	return !current.IsZero() && current.Equal(startedAt)
}

// CheckCompact re-samples activity after an unsuccessful overflow claim.
// A new task prevents replacement but still allows in-place compaction.
func (p *Process) CheckCompact(afterScan bool) (scan bool, err error) {
	busy, compacting, manual, tasks := p.Activity()
	switch {
	case compacting || afterScan && manual:
		return false, Refusal(assistantwire.CodeConversationCompacting, "\u6b63\u5728\u538b\u7f29", "")
	case busy:
		return false, Refusal("busy", "\u6b63\u5728\u56de\u7b54\uff0c\u7b49\u8fd9\u4e00\u8f6e\u7ed3\u675f\u518d\u538b\u7f29", "")
	}
	return !afterScan && p.KeepsRefusedTurn() && tasks == 0, nil
}

// A running-only request may restart a process that was stopped to repair its own overflowing tail.
func CheckCompactRestart(onlyRunning, healed bool) error {
	if onlyRunning && !healed {
		return Refusal("not_running", "\u8fd9\u4e2a\u5bf9\u8bdd\u7684\u8fdb\u7a0b\u6ca1\u6709\u5728\u8fd0\u884c\uff0c\u4e0d\u4e3a\u538b\u7f29\u542f\u52a8\u5b83", "")
	}
	return nil
}

// PlanColdCompact restores the saved profile and returns the origin and
// category checks to run before starting the process.
func PlanColdCompact(st record.View, current modelswitch.Execution, isGuest, visitor, main, answered bool) (execution modelswitch.Execution, requireOrigin, restrictCategories bool) {
	e := modelswitch.Execution{
		Source:                  st.ModelSource(),
		Model:                   st.Model(),
		Effort:                  st.ModelEffort(),
		UseEffort:               st.ModelFingerprint() != "",
		Fingerprint:             st.ModelFingerprint(),
		MainCompactWindow:       st.MainCompactWindow(),
		ConfigDir:               st.ConfigDir(),
		SupervisionInstructions: st.SupervisionInstructions(),
		SupervisionRole:         st.SupervisionRole(),
		StyleInstructions:       st.StyleInstructions(),
		Origin:                  st.Origin(),
		OriginKnown:             st.OriginKnown(),
		FollowsSetting:          st.FollowsSetting(),
		PersistedModel:          st.Model() != "" && !isGuest && !st.Visitor()}
	e.Visitor = !isGuest && (st.Visitor() || visitor)
	e.IsMain = main && !e.Visitor
	if current.OriginKnown {
		e.Origin, e.OriginKnown = current.Origin, true
	}
	owner := !isGuest && !e.Visitor
	return e, owner && !e.OriginKnown, owner && (!answered || (current.Categories == nil && !current.CategoriesUnknown))
}

// AuthorizeExternalCompact refreshes execution authority without adopting an
// unrelated adapter or replacing the saved conversation profile.
func AuthorizeExternalCompact(ctx context.Context, launcher, resolved string, current modelswitch.Execution, e *modelswitch.Execution) error {
	if resolved != launcher || current.External == nil {
		return ExternalRefusal(ctx, "adapter_scope_required")
	}
	e.Model, e.Effort = current.Model, current.Effort
	e.UseEffort, e.Fingerprint = current.UseEffort, current.Fingerprint
	e.Runtime, e.IsMain, e.External = current.Runtime, current.IsMain, current.External
	return nil
}

// PrepareOpening records the resolved identity before tool selection at spawn.
func (c Compactions) PrepareOpening(ctx context.Context, id, launcher, cwd string, st record.View, isGuest, readsClaudeFile bool, current modelswitch.Execution, execution *modelswitch.Execution) {
	ApplyColdCompactOpening(st.Opening(), isGuest || execution.Visitor, cwd, !readsClaudeFile,
		current.SupervisionResolved, current.SupervisionInstructions, current.SupervisionRoleResolved, current.SupervisionRole,
		current.StyleResolved, current.StyleInstructions,
		&execution.FixedInstructions, &execution.SupervisionInstructions, &execution.SupervisionRole,
		&execution.StyleInstructions, &execution.SystemPrompt, &execution.OpeningFrozen)
	// It starts as a send would: in interactive Claude Code while the setting is on (#10058; tui.Wanted leaves guests
	// and plan mode in print mode), so neither the compaction nor the next message runs a process of the other kind.
	execution.Interactive = current.Interactive && !execution.Visitor
	// The manager's current refresh role, read afresh (#12786): a main or lead conversation compacted cold
	// starts with its proxy again (a new, empty one: the compacted prefix is captured anew), anything else
	// without one.
	execution.CacheKeepalive = current.CacheKeepalive
	if execution.Visitor {
		execution.FixedInstructions, execution.SupervisionInstructions, execution.SupervisionRole, execution.CacheKeepalive, execution.MainCompactWindow = "", "", assistantwire.SupervisionRoleNone, nil, 0
	}
	if proto.IsExternalLauncher(launcher) {
		execution.StartupContext = ctx
	}
	if st.Origin() != execution.Origin || st.OriginKnown() != execution.OriginKnown || (!st.Visitor() && execution.Visitor) {
		// Tool selection reads session state during spawn, so record the explicit decision before the process
		// can start. The comparison uses the pre-spawn sample; the operation itself writes the resolved values once.
		c.records.AttestCompactOrigin(id, launcher, cwd, execution.Origin, execution.OriginKnown, execution.Visitor)
	}
}

// SaveOpening stores only changes for a successfully started process.
func (c Compactions) SaveOpening(id, launcher, cwd string, st record.View, execution modelswitch.Execution) {
	if st.SupervisionInstructions() != execution.SupervisionInstructions || st.SupervisionRole() != execution.SupervisionRole ||
		st.StyleInstructions() != execution.StyleInstructions {
		c.records.SaveCompactPolicy(id, launcher, cwd, execution.SupervisionInstructions, execution.SupervisionRole, execution.StyleInstructions)
	}
}
