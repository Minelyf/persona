package localext

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/rpc"
)

// SkillImportHost supplies the assistant-directory preparation result and the
// import service owned by the assistant domain.
type SkillImportHost interface {
	PrepareSkillDir(string) (string, error)
	SkillImporter() *assistantskills.Importer
}

// ImportSkill serves skills.import after request validation. The manager-to-node
// scope and directory are validated by ParseSkillImport; the host prepares the
// assistant directory and runs the import service.
func ImportSkill(ctx context.Context, raw json.RawMessage, host SkillImportHost) (any, error) {
	in, dir, scope, err := ParseSkillImport(raw)
	if err != nil {
		if code := SkillImportErrorCode(err); code != "" {
			return nil, &rpc.Error{Code: code, Message: code}
		}
		return nil, err
	}
	cwd, err := host.PrepareSkillDir(dir)
	if err != nil {
		return nil, &rpc.Error{Code: "skill_environment_changed", Message: "skill_environment_changed"}
	}
	out, err := host.SkillImporter().Import(ctx, assistantskills.ImportTarget{Scope: scope, Cwd: cwd}, in)
	var importErr *assistantskills.ImportError
	if errors.As(err, &importErr) {
		return nil, &rpc.Error{Code: importErr.Code, Message: importErr.Code}
	}
	return out, err
}
