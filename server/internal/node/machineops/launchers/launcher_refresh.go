package launchers

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/node/netdiag"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	ManagedLaunchConfigEnv   = "PERSONA_MANAGED_LAUNCHER_CONFIG"
	ManagedSettingsConfigEnv = "PERSONA_MANAGED_LAUNCHER_SETTINGS"
)

// The revision tells the node when to pull. The resolved configuration tells it whether the process must change:
// re-saving a provider, changing its device scope or comparing with a legacy push must not force a restart.
func ManagedClaudeFingerprint(l proto.ManagedLauncher) string {
	clear := modelswitch.EnvClearFor(l)
	slices.Sort(clear)
	effort := modelswitch.LauncherDefaultEffort(l)
	modelEfforts := modelswitch.ModelEffortDefaultsFor(l)
	var noEffort []string
	if effort != "" || len(modelEfforts) > 0 {
		noEffort = modelswitch.NoEffortModels(l)
		slices.Sort(noEffort)
	}
	data, _ := json.Marshal(struct {
		Env, Clear, Args, NoEffort []string
		Settings                   map[string]string
		OutputLimits               map[string]int
		Model, Effort              string
		ModelDefaultEfforts        modelswitch.ModelEffortDefaults `json:",omitempty"`
		MergeNoProxy               bool
		DisableOneMillionSuffix    bool   `json:",omitempty"`
		Local                      bool   `json:",omitempty"`
		Program                    string `json:",omitempty"`
	}{
		Env: ManagedEnv(l), Clear: slices.Compact(clear), Args: append([]string(nil), l.Args...), NoEffort: noEffort,
		Settings: ManagedSettingsEnv(l), OutputLimits: modelswitch.OutputLimits(l), Model: l.Model, Effort: effort,
		ModelDefaultEfforts: modelEfforts, MergeNoProxy: modelswitch.MergesNoProxy(l),
		DisableOneMillionSuffix: l.DisableOneMillionSuffix, Local: l.Local, Program: l.Program,
	})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Keep the stamp on the actual process, so a reconnect or a new Claude in the same pane cannot inherit a node's
// observation of its predecessor. A saved herdr resume command can point to older settings than launcher.env served.
func ManagedLaunchStamp(name, config, settings, nodeDir string) string {
	stamp := name + ":" + config
	if filepath.Dir(settings) == filepath.Join(nodeDir, "launcher-settings") {
		if parsed, err := ReadSettings(settings, nodeDir, ""); err == nil {
			env, _ := parsed["env"].(map[string]any)
			if version, _ := env[ManagedSettingsConfigEnv].(string); len(version) == sha256.Size*2 {
				stamp += ":" + version
			}
		}
	}
	return stamp
}

func ParseProcessEnviron(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	env := make(map[string]string)
	for field := range strings.SplitSeq(string(raw), "\x00") {
		if key, value, ok := strings.Cut(field, "="); ok {
			env[key] = value
		}
	}
	return env
}

// Revision is the configuration observed on the running process. For older
// processes the session owner must first verify that the record still owns it.
type Revision struct {
	name, fingerprints string
	stamped            bool
	env                map[string]string
}

func ReadRevision(env map[string]string) Revision {
	name, fingerprints, stamped := strings.Cut(env[ManagedLaunchConfigEnv], ":")
	return Revision{name, fingerprints, stamped, env}
}

func (r Revision) Stamped() bool { return r.stamped }

func (r Revision) Candidate(catalog *machineops.ManagedLaunchers, recorded string) (proto.ManagedLauncher, bool) {
	name := r.name
	if !r.stamped {
		name = recorded
	}
	l, ok := catalog.Launcher(name)
	return l, ok && l.AgentType() == "claude"
}

// Change returns the new fingerprint only when the running process needs a restart.
func (r Revision) Change(l proto.ManagedLauncher, name string) (string, bool) {
	if l.Name != name || l.AgentType() != "claude" {
		return "", false
	}
	config := ManagedClaudeFingerprint(l)
	if !r.stamped {
		return config, modelswitch.LegacyManagedConfigDiffers(r.env, l, netdiag.ProxyVars)
	}
	process, settings, _ := strings.Cut(r.fingerprints, ":")
	return config, process != config || (settings != "" && settings != config)
}

// Current rechecks the revision after the switch owner verified the pane.
func Current(catalog *machineops.ManagedLaunchers, name, config string) bool {
	l, ok := catalog.Launcher(name)
	return ok && !l.Withheld && l.AgentType() == "claude" && ManagedClaudeFingerprint(l) == config
}
