package localext

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/host"
)

// HasMentions reports whether text contains explicit skill references. It is
// the cheap hot-path gate: ordinary messages return before any environment
// probe, settings read, shell invocation or catalog scan.
func HasMentions(text string) (bool, error) {
	refs, err := assistantskills.References(text)
	if err != nil {
		return false, err
	}
	return len(refs) > 0, nil
}

// Target is the pure, in-memory resolution of the launcher/runtime branch.
// The root fills only the facts that the target branch needs after receiving
// it; no profile, settings, shell or process fact is read before this point.
type target struct {
	Launcher string
	Agy      bool
}

// ResolveTarget performs the runtime/launcher decision without IO beyond the
// plain descriptors already read into facts. It mirrors the historical order:
// guest rejection, Agy runtime classification, state launcher fallback and
// finally the built-in Claude default.
func ResolveTarget(in request, f facts) (target, error) {
	if in.Owner == "" || !filepath.IsAbs(in.Cwd) {
		return target{}, errors.New("skill catalog requires an assistant execution environment")
	}
	if f.Guest {
		return target{}, errors.New("skill selection is unavailable for this runtime")
	}
	launcher, isRuntime, err := classifyAgy(in, f)
	if err != nil {
		return target{}, err
	}
	if isRuntime {
		if in.ConfigDir != "" {
			return target{}, errors.New(assistantwire.ConfigDirClaudeOnly)
		}
		return target{Launcher: launcher, Agy: true}, nil
	}
	if in.Launcher == "" && in.SessionID != "" && f.HasLauncher && f.Launcher != "" &&
		!f.AssistantRuntime.Found && !f.RuntimeOf.Found &&
		(!f.ManagedFound || f.ManagedAgent != agyAgent) {
		in.Launcher = f.Launcher
	}
	if in.Launcher == "" {
		in.Launcher = "claude"
	}
	return target{Launcher: in.Launcher}, nil
}

// KindPlan tells the root which non-Agy branch-specific facts to fill. The
// root branches on these booleans rather than comparing a CLI name itself.
type kindPlan struct {
	Claude bool
	Codex  bool
}

// PlanKind maps the resolved agent family to the owner branch.
func PlanKind(family string) kindPlan {
	switch family {
	case "codex":
		return kindPlan{Codex: true}
	case "claude":
		return kindPlan{Claude: true}
	default:
		return kindPlan{}
	}
}

// SessionPlan is the pure session-source decision: a Codex thread, a live
// Claude pane, or unavailable. The root uses it to fill only the matching
// branch facts before calling SessionCatalog.
type sessionPlan struct {
	Thread   bool
	Pane     bool
	Launcher string
}

// PlanSession mirrors SessionCatalog's source gates without reading any
// branch-specific environment facts.
func PlanSession(owner, id string, f facts) sessionPlan {
	if f.Guest || owner == "" || id == "" || f.AssistantSession || f.RuntimeAssistant {
		return sessionPlan{}
	}
	if f.ThreadOK && f.ThreadCaller != nil {
		return sessionPlan{Thread: true}
	}
	if !f.PaneLive || (f.PaneAgent != "" && f.PaneAgent != "claude") {
		return sessionPlan{}
	}
	if f.PaneCwd == "" || !filepath.IsAbs(f.PaneCwd) || f.PendingSwitch {
		return sessionPlan{}
	}
	if !f.PaneKindOK || (f.PaneKind != host.Herdr && f.PaneKind != host.HerdrCore && f.PaneKind != host.Orca) {
		return sessionPlan{}
	}
	launcher := f.Launcher
	if launcher == "" {
		launcher = f.InferredLauncher
	}
	if launcher == "" {
		return sessionPlan{}
	}
	return sessionPlan{Pane: true, Launcher: launcher}
}

// SelectMentionsRequest resolves references for an already normalized request
// and facts. The root calls HasMentions before assembling facts; this repeat
// check keeps the owner entry self-contained for direct callers and tests.
func SelectMentionsRequest(ctx context.Context, in request, f facts, text string) ([]assistantskills.Entry, error) {
	has, err := HasMentions(text)
	if err != nil {
		return nil, SelectionError(err)
	}
	if !has {
		return nil, nil
	}
	catalog, err := Catalog(ctx, in, f)
	if err != nil {
		return nil, SelectionError(err)
	}
	selected, err := assistantskills.Resolve(text, catalog.Skills)
	if err != nil {
		return nil, SelectionError(err)
	}
	return selected, nil
}
