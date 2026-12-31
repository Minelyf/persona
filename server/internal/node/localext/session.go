package localext

import (
	"context"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/nwverse/persona/server/internal/assistantskills"
)

// SessionCatalog derives the execution environment from the target session,
// never from client paths or launchers. A catalog read does not join, resume
// or start a conversation.
func SessionCatalog(ctx context.Context, owner, id string, f facts) (assistantskills.Catalog, error) {
	plan := PlanSession(owner, id, f)
	if !plan.Thread && !plan.Pane {
		return unavailableCatalog()
	}
	if plan.Thread {
		return threadCatalog(ctx, owner, id, f)
	}
	return Catalog(ctx, request{Owner: owner, Machine: f.Machine, SessionID: id,
		Cwd: f.PaneCwd, Launcher: plan.Launcher, ConfigDir: f.SelectedConfigDir, Scope: id}, f)
}

func unavailableCatalog() (assistantskills.Catalog, error) {
	return assistantskills.Catalog{}, SelectionError(assistantskills.ErrReference)
}

// threadCatalog reads the skill catalog of a Codex app-server thread, keeping
// the connection and thread as the execution boundary. A service failure never
// falls back to another CLI.
func threadCatalog(ctx context.Context, owner, id string, f facts) (assistantskills.Catalog, error) {
	unavailable := func() (assistantskills.Catalog, error) {
		return assistantskills.Catalog{}, SelectionError(assistantskills.ErrReference)
	}
	if !filepath.IsAbs(f.ThreadCwd) {
		return unavailable()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out CodexSkillList
	if err := f.ThreadCaller.Call(ctx, "skills/list",
		map[string]any{"cwds": []string{f.ThreadCwd}, "forceReload": true}, &out); err != nil {
		return unavailable()
	}
	entries, complete, err := CodexSkillEntries(f.ThreadCwd, f.Home, out)
	if err != nil {
		return unavailable()
	}
	scope, _ := json.Marshal([]string{owner, f.Machine, id, f.ThreadCwd, f.ThreadHome, f.ThreadGen})
	return assistantskills.Catalog{Version: 1, Complete: complete, Skills: assistantskills.Bind(string(scope), entries)}, nil
}

// SelectSessionMentions resolves explicit skill references for a live session.
func SelectSessionMentions(ctx context.Context, id, text string, f facts) ([]assistantskills.Entry, error) {
	refs, err := assistantskills.References(text)
	if err != nil {
		return nil, SelectionError(err)
	}
	if len(refs) == 0 {
		return nil, nil
	}
	owner := OwnerFromContext(ctx)
	catalog, err := SessionCatalog(ctx, owner, id, f)
	if err != nil {
		return nil, err
	}
	selected, err := assistantskills.Resolve(text, catalog.Skills)
	if err != nil {
		return nil, SelectionError(err)
	}
	return selected, nil
}
