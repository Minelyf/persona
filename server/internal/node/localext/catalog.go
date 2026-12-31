package localext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantskills"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"
	"github.com/nwverse/persona/server/internal/proto"
)

// request describes the execution environment a skill catalog is read for.
type request struct {
	Owner     string `json:"skill_owner"`
	Machine   string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Launcher  string `json:"launcher"`
	ConfigDir string `json:"config_dir"`
	Scope     string `json:"-"`
	ReadOnly  bool   `json:"-"`
}

// Catalog resolves the skills visible in one assistant execution environment.
// The root supplies the execution facts; every runtime decision is made here.
func Catalog(ctx context.Context, in request, f facts) (assistantskills.Catalog, error) {
	out := assistantskills.Catalog{Version: 1, Skills: []assistantskills.Entry{}}
	var entries []assistantskills.Entry
	target, err := ResolveTarget(in, f)
	if err != nil {
		return out, err
	}
	in.Launcher = target.Launcher
	if target.Agy {
		entries, err = agyCatalog(in, f)
	} else {
		if f.AgentError != nil {
			return out, f.AgentError
		}
		plan := PlanKind(f.AgentFamily)
		switch {
		case plan.Codex:
			entries, out.Complete, err = codexCatalog(ctx, in, f)
		case plan.Claude:
			entries, err = claudeCatalog(in, f)
		default:
			err = errors.New("skill selection is unavailable for this runtime")
		}
	}
	if err != nil {
		return out, err
	}
	// Keep the empty fifth field so references from older nodes still bind.
	identity := []string{in.Owner, in.Machine, in.Cwd, in.Launcher, "", in.ConfigDir, f.Fingerprint}
	if in.Scope != "" {
		identity = append(identity, in.Scope)
	}
	scope, _ := json.Marshal(identity)
	out.Skills = assistantskills.Bind(string(scope), entries)
	return out, nil
}

// ShouldSyncRuntimeSkills reports whether an agy catalog read also provisions
// the runtime's project skill directory. The root performs the filesystem
// sync as a side effect before discovery; the condition is decided here.
func ShouldSyncRuntimeSkills(readOnly, prepared bool) bool {
	return !readOnly && prepared
}

func claudeCatalog(in request, f facts) ([]assistantskills.Entry, error) {
	profile := f.ProfileDir
	if profile == "" && in.ConfigDir != "" && in.ConfigDir != "default" && filepath.IsAbs(in.ConfigDir) {
		// Direct callers (and tests) may supply the selected config directory
		// without a resolved profile dir. The normalized "default" marker is
		// Claude's unset-directory value, not a path.
		profile = in.ConfigDir
	}
	if profile == "" {
		profile = filepath.Join(f.Home, ".claude")
	}
	roots := []assistantskills.Root{{Path: filepath.Join(profile, "skills"), Source: "user"}}
	for dir, depth := filepath.Clean(in.Cwd), 0; depth < 64; depth++ {
		rel, _ := filepath.Rel(in.Cwd, dir)
		roots = append(roots, assistantskills.Root{Path: filepath.Join(dir, ".claude", "skills"), Source: "project · " + rel})
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	entries, err := assistantskills.LocalCatalog(roots)
	if err != nil {
		return nil, err
	}
	var own map[string]any
	if f.OwnSettings != "" {
		own, err = readLauncherSettings(f.OwnSettings, in.Cwd, f.Home)
		if err != nil {
			return nil, errors.New("cannot establish the launcher's skill settings")
		}
	}
	return VisibleClaudeSkills(entries, profile, in.Cwd, readSettingsFile,
		readManagedSettings(f), map[string]any{"skillOverrides": f.UserOverrides}, own)
}

func readManagedSettings(f facts) func() ([]map[string]any, error) {
	paths := f.ManagedPaths
	return func() ([]map[string]any, error) {
		return ReadClaudeManagedSettings(paths.MacFiles, paths.MacDirs,
			paths.LinuxFiles, paths.LinuxDirs, os.Getenv("ProgramFiles"), readSettingsFile)
	}
}

// Use the same handling of blank files, UTF-8 BOMs and JSON null as Claude.
func readSettingsFile(path string) (map[string]any, error) {
	raw, err := claude.ReadSettingsRaw(path)
	if err != nil || raw == nil {
		return nil, err
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		var decoded any
		if err := json.Unmarshal(value, &decoded); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
		out[key] = decoded
	}
	return out, nil
}

// readLauncherSettings parses a launcher --settings argument: inline JSON or a
// file path relative to cwd, with ~ and $HOME expansion.
func readLauncherSettings(arg, cwd, home string) (map[string]any, error) {
	s := strings.TrimSpace(arg)
	if strings.HasPrefix(s, "{") {
		var out map[string]any
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]any{}
		}
		return out, nil
	}
	path := expandShellPath(s, home)
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func expandShellPath(p, home string) string {
	for _, h := range []string{"${HOME}", "$HOME"} {
		if p == h || strings.HasPrefix(p, h+"/") {
			p = "~" + p[len(h):]
			break
		}
	}
	return proto.ExpandHome(p, home)
}

// NewRequest builds a catalog request from the manager-supplied values.
func NewRequest(owner, machine, sessionID, cwd, launcher, configDir string) request {
	return request{Owner: owner, Machine: machine, SessionID: sessionID, Cwd: cwd,
		Launcher: launcher, ConfigDir: configDir}
}

// SkillRequest is the exported alias of the catalog request input.
type SkillRequest = request
