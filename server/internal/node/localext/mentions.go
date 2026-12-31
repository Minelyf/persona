package localext

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/prompts"
)

// SelectMentions validates explicit skill references in text against the
// catalog of the assistant execution environment and resolves them. Text
// without references selects nothing.
func SelectMentions(ctx context.Context, id, cwd, launcher, configDir, text string, f facts) ([]assistantskills.Entry, error) {
	return SelectMentionsRequest(ctx, request{Owner: OwnerFromContext(ctx), Machine: f.Machine,
		SessionID: id, Cwd: cwd, Launcher: launcher, ConfigDir: configDir}, f, text)
}

// Instructions renders the exact-file instruction block for selected skills.
func Instructions(entries []assistantskills.Entry) string {
	skills := make([]prompts.AssistantSelectedSkill, len(entries))
	for i, e := range entries {
		skills[i] = prompts.AssistantSelectedSkill{Name: e.Name, Path: e.Path, Ref: e.ID}
	}
	return prompts.RenderAssistantSelectedSkills(skills)
}

// ListSkills lists shared skills visible for a prepared assistant directory.
func ListSkills(selection assistantskills.Selection) map[string]any {
	return map[string]any{"skills": assistantskills.List(assistantskills.UserDir(), selection)}
}
