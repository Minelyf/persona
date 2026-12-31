package localext

import (
	"context"
	"io/fs"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

// EmptyInspection keeps files encoded as an empty array on every refusal.
func EmptyInspection(status assistantwire.SkillInspectStatus) assistantwire.SkillInspection {
	return assistantwire.SkillInspection{Status: status, Files: []assistantwire.SkillInspectFile{}}
}

// PlanInspection rejects invalid paths and launcher names before any directory
// lookup. Only a CLI inspection needs a read-only catalog request.
func PlanInspection(in assistantwire.SkillInspectRequest) (request, *assistantwire.SkillInspection) {
	if !assistantwire.ValidSkillInspectFile(in.File) {
		out := EmptyInspection(assistantwire.SkillInspectNotFound)
		return request{}, &out
	}
	if in.Scope == assistantwire.SkillInspectCLI {
		if !shellcmd.NameRe.MatchString(in.Launcher) {
			out := EmptyInspection(assistantwire.SkillInspectUnavailable)
			return request{}, &out
		}
		return request{Owner: in.Owner, Machine: in.Machine.String(), Cwd: in.Cwd,
			Launcher: in.Launcher, ConfigDir: in.ConfigDir, ReadOnly: true}, nil
	}
	return request{}, nil
}

// Inspect answers a validated request using the selected shared skills or
// the normalized read-only CLI catalog.
func Inspect(ctx context.Context, in assistantwire.SkillInspectRequest, req request, f facts) assistantwire.SkillInspection {
	out := EmptyInspection(assistantwire.SkillInspectNotFound)
	switch in.Scope {
	case assistantwire.SkillInspectShared:
		source, embedded, dir := assistantskills.LocateSharedSkill(assistantskills.UserDir(), f.Selection, in.Name)
		out.Source = source
		if embedded != nil {
			inspectSkillFiles(ctx, embedded, embedded.Open, in.File, &out)
		} else if dir != "" {
			inspectDiskSkill(ctx, dir, in.File, &out)
		}
	case assistantwire.SkillInspectCLI:
		catalog, err := Catalog(ctx, req, f)
		if err != nil {
			out.Status = assistantwire.SkillInspectUnavailable
			return out
		}
		var dir string
		for _, skill := range catalog.Skills {
			if skill.Name == in.Name {
				if dir != "" {
					out.Status = assistantwire.SkillInspectUnavailable
					return out
				}
				dir = skill.Directory
			}
		}
		if dir != "" {
			out.Source = assistantwire.SkillInspectLocalCLI
			inspectDiskSkill(ctx, dir, in.File, &out)
		}
	}
	return out
}

func inspectDiskSkill(ctx context.Context, dir, file string, out *assistantwire.SkillInspection) {
	InspectDiskSkill(ctx, dir, file, out, localpath.OpenNoBlockInRoot)
}

func inspectSkillFiles(ctx context.Context, files fs.FS, open func(string) (fs.File, error), file string, out *assistantwire.SkillInspection) {
	InspectSkillFiles(ctx, files, open, file, out)
}
