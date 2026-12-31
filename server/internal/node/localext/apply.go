package localext

import (
	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/nodeproto"
)

// ApplyAgentSkills applies the manager's extension skill set to the Agents'
// plugin under root. A skill whose files did not check is left as it was and
// named in skipped; the others are applied and the answer says which skills to
// send with their files. A set refused as a whole (a name or path that is not
// one) changes nothing and is the call's error.
func ApplyAgentSkills(p nodeproto.AgentSkillsApply, root string) (nodeproto.AgentSkillsApplied, error, error) {
	if p.Skills == nil {
		return nodeproto.AgentSkillsApplied{Need: []string{}}, nil, nil // a manager that cannot say: nothing changes
	}
	skills := make([]assistantskills.PluginSkill, 0, len(p.Skills))
	for _, s := range p.Skills {
		skills = append(skills, assistantskills.PluginSkill{
			Name: s.Name, Plugin: s.Extension, Digest: s.Digest,
			Files: s.Files, Programs: s.Programs, Granted: s.Granted,
		})
	}
	need, skipped, err := assistantskills.ApplyAgentSkills(root, skills)
	if err != nil {
		return nodeproto.AgentSkillsApplied{}, nil, err
	}
	if need == nil {
		need = []string{}
	}
	return nodeproto.AgentSkillsApplied{Need: need}, skipped, nil
}
