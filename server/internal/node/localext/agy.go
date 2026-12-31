package localext

import (
	"errors"

	"github.com/nwverse/persona/server/internal/assistantskills"
	usagemeterlocal "github.com/nwverse/persona/server/internal/usagemeter/local"
)

const agyAgent = "agy"

// classifyAgy resolves whether the request targets a runtime-backed assistant
// and verifies a connected, assistant-capable Antigravity runtime. Non-agy
// runtimes, non-assistant sessions, disconnected runtimes and launcher/session
// mismatches are rejected rather than falling through to Claude/Codex.
func classifyAgy(in request, f facts) (launcher string, isRuntime bool, err error) {
	if f.RuntimeAssistant {
		if in.Launcher != "" && !f.AssistantRuntime.Found {
			return "", true, errors.New("skill selection is unavailable for this runtime")
		}
		rl := launcherOr(in.Launcher, f.Launcher)
		h := f.AssistantRuntime
		owner := f.OwnerRuntime
		if !h.Found {
			if owner.Found {
				h = owner
				rl = owner.ID
			}
		}
		if owner.Found && (h.ID != owner.ID || h.Serial != owner.Serial) {
			return "", true, errors.New("skill selection is unavailable for this runtime")
		}
		if !h.Found || !h.Assistant || h.Agent != agyAgent {
			return "", true, errors.New("skill selection is unavailable for this runtime")
		}
		if rl == "" {
			rl = h.ID
		}
		return rl, true, nil
	}
	if f.RuntimeSessionID {
		return "", true, errors.New("skill selection is unavailable for this runtime")
	}
	if in.Launcher == "" {
		return "", false, nil
	}
	if !f.AssistantRuntime.Found {
		if f.RuntimeOf.Found {
			return "", true, errors.New("skill selection is unavailable for this runtime")
		}
		if f.ManagedFound && f.ManagedAgent == agyAgent {
			return "", true, errors.New("skill selection is unavailable for this runtime")
		}
		return "", false, nil
	}
	if in.SessionID != "" || !f.AssistantRuntime.Assistant || f.AssistantRuntime.Agent != agyAgent {
		return "", true, errors.New("skill selection is unavailable for this runtime")
	}
	return in.Launcher, true, nil
}

func launcherOr(launcher, own string) string {
	if launcher != "" {
		return launcher
	}
	return own
}

// agyCatalog discovers bounded local skill roots in deterministic precedence
// (workspace ancestors -> user -> builtin) and deduplicates by path and name.
func agyCatalog(in request, f facts) ([]assistantskills.Entry, error) {
	roots := AgySkillRoots(in.Cwd, f.Home, agyDataRoot(f.Home))
	entries, err := assistantskills.LocalCatalog(roots)
	if err != nil {
		return nil, err
	}
	return DedupeSkillsByName(entries), nil
}

func agyDataRoot(home string) string {
	return usagemeterlocal.AgyDataRoot(home)
}
