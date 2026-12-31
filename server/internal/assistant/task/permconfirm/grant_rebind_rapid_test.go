package permconfirm

import (
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
	"pgregory.net/rapid"
)

func rapidGrant(t *rapid.T, tag string) db.TodoDecisionRow {
	return db.TodoDecisionRow{
		ID:                 "dec-" + rapid.SampledFrom([]string{"1", "2", "3"}).Draw(t, tag+"_id"),
		ExecutionMode:      rapid.SampledFrom([]string{proto.ModeDefault, "acceptEdits", "auto", proto.ModeBypass}).Draw(t, tag+"_mode"),
		ExecutionWorkspace: rapid.SampledFrom([]string{"/code/app", "/home/user/app", "/code/other"}).Draw(t, tag+"_workspace"),
		ExecutionRole:      rapid.SampledFrom([]string{"", "dev", "review"}).Draw(t, tag+"_role"),
		ExecutionLauncher:  rapid.SampledFrom([]string{"claude", "codex", "cc-wrap"}).Draw(t, tag+"_launcher"),
		ExecutionHost:      rapid.SampledFrom([]string{"herdr", "orca", ""}).Draw(t, tag+"_host"),
		ExecutionAgent:     rapid.SampledFrom([]string{"claude", "codex"}).Draw(t, tag+"_agent"),
		SourceMachine:      rapid.SampledFrom([]string{"box", "mac"}).Draw(t, tag+"_machine"),
	}
}

// A read-only role grant can rebind its role and an isolated workspace, but never its machine, launcher, host,
// agent, mode or capability. A non-read-only grant stays pinned to every recorded target field.
func TestRapidExecutionGrantRebindStaysFailClosed(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		grant := rapidGrant(t, "grant")
		readonlyGrant := rapid.Bool().Draw(t, "readonly_grant")
		isolated := rapid.Bool().Draw(t, "isolated")
		tier := rapid.SampledFrom([]string{"", "dev", "review", "other"}).Draw(t, "tier")
		launcher := rapid.SampledFrom([]string{"", "claude", "codex", "cc-wrap"}).Draw(t, "launcher")
		host := rapid.SampledFrom([]string{"", "herdr", "orca"}).Draw(t, "host")
		cwd := rapid.SampledFrom([]string{"/code/app", "/home/user/app", "/code/other", "/tmp/elsewhere"}).Draw(t, "cwd")
		runDir := rapid.SampledFrom([]string{"/code/app", "/home/user/app", "/code/other", "/tmp/elsewhere"}).Draw(t, "run_dir")
		sameMachine := rapid.Bool().Draw(t, "same_machine")
		hasMachine := rapid.Bool().Draw(t, "has_machine")
		permission := rapid.SampledFrom([]string{"", proto.ModeDefault, "acceptEdits", "auto", proto.ModeBypass}).Draw(t, "permission")
		capability := rapid.SampledFrom([]string{"", "workspace", "full", "readonly"}).Draw(t, "capability")
		wsNonNone := rapid.Bool().Draw(t, "ws_non_none")
		wsExisting := rapid.Bool().Draw(t, "ws_existing")
		wsPath := rapid.SampledFrom([]string{"", "/code/app", "/home/user/app", "/code/other", "/tmp/elsewhere"}).Draw(t, "ws_path")

		err := ValidateExecutionGrant(grant, launcher, host, tier, cwd, runDir, sameMachine, hasMachine, permission, capability,
			wsNonNone, wsExisting, wsPath, readonlyGrant, isolated)
		roleOK := tier == "" || tier == grant.ExecutionRole || readonlyGrant
		workspaceRebound := isolated && (readonlyGrant || cwd != grant.ExecutionWorkspace || runDir != grant.ExecutionWorkspace)
		workspaceOK := workspaceRebound || cwd == grant.ExecutionWorkspace && runDir == grant.ExecutionWorkspace
		wsOK := workspaceRebound || !wsNonNone || wsExisting && wsPath == grant.ExecutionWorkspace
		wantOK := grant.ExecutionWorkspace != "" && strings.HasPrefix(grant.ExecutionWorkspace, "/") &&
			grant.ExecutionLauncher != "" && grant.ExecutionAgent != "" &&
			(launcher == "" || launcher == grant.ExecutionLauncher) &&
			(host == "" || host == grant.ExecutionHost) && roleOK && workspaceOK &&
			(!hasMachine || sameMachine) &&
			(permission == "" || permission == grant.ExecutionMode) &&
			(capability == "" || capability == dispatchcap.ModeRequiredCeiling(grant.ExecutionMode)) && wsOK
		if (err == nil) != wantOK {
			t.Fatalf("ValidateExecutionGrant(%+v, readonly=%v isolated=%v tier=%q launcher=%q host=%q cwd=%q run=%q sameMachine=%v hasMachine=%v perm=%q cap=%q ws=%v/%v/%q) = %v, want ok=%v",
				grant, readonlyGrant, isolated, tier, launcher, host, cwd, runDir, sameMachine, hasMachine, permission, capability,
				wsNonNone, wsExisting, wsPath, err, wantOK)
		}
		if err != nil && !errors.Is(err, ErrExecutionPermissionChanged) {
			t.Fatalf("unexpected error kind: %v", err)
		}
	})
}

// A read-only grant never starts the read-only role or a read-only launch; switching to a writable role is allowed
// only for such a grant and every other start field stays pinned.
func TestRapidExecutionStartRoleRebindStaysFailClosed(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		grant := rapidGrant(t, "grant")
		grantOK := rapid.Bool().Draw(t, "grant_ok")
		readonlyGrant := rapid.Bool().Draw(t, "readonly_grant")
		readonly := rapid.Bool().Draw(t, "readonly")
		permission := rapid.SampledFrom([]string{proto.ModeDefault, "acceptEdits", "auto", proto.ModeBypass}).Draw(t, "permission")
		machineID := rapid.SampledFrom([]string{"box", "mac"}).Draw(t, "machine_id")
		taskMachine := rapid.SampledFrom([]string{"box", "mac"}).Draw(t, "task_machine")
		execDecisionID := rapid.SampledFrom([]string{grant.ID, "dec-other"}).Draw(t, "exec_decision")
		preset := rapid.SampledFrom([]string{"", "dev", "review"}).Draw(t, "preset")
		launcher := rapid.SampledFrom([]string{"claude", "codex", "cc-wrap"}).Draw(t, "launcher")
		host := rapid.SampledFrom([]string{"herdr", "orca", ""}).Draw(t, "host")
		agent := rapid.SampledFrom([]string{"claude", "codex"}).Draw(t, "agent")
		capability := rapid.SampledFrom([]string{"workspace", "full", "readonly", ""}).Draw(t, "capability")
		legacyMode := rapid.SampledFrom([]string{proto.ModeDefault, "acceptEdits", "auto", proto.ModeBypass}).Draw(t, "legacy_mode")
		launch := assistantwire.ResolvedLaunchWire{Preset: preset, LegacyLauncher: launcher, Host: host, Capability: capability, LegacyMode: legacyMode}
		fit := models.StartAgent{Agent: agent, Snapshot: agent, Source: "zshrc"}
		machineEngine := rapid.SampledFrom([]string{"", "herdr", "orca"}).Draw(t, "machine_engine")

		err := ValidateExecutionStart(readonly, permission, machineID, machineEngine, taskMachine, execDecisionID, launch, fit, grant, grantOK, readonlyGrant)
		supported := SupportsConfirmedMode(machineEngine, launch, fit, permission)
		wantOK := supported && !readonly && machineID == taskMachine && capability != "readonly" && legacyMode == permission &&
			grantOK && grant.ID == execDecisionID && grant.ExecutionMode == permission &&
			(readonlyGrant || grant.ExecutionRole == preset) &&
			grant.ExecutionLauncher == firstNonEmpty(launcher, launch.Runtime) && grant.ExecutionAgent == agent &&
			grant.ExecutionHost == firstNonEmpty(host, machineEngine)
		if (err == nil) != wantOK {
			t.Fatalf("ValidateExecutionStart(readonly=%v perm=%q launch=%+v grant=%+v ok=%v readonlyGrant=%v) = %v, want ok=%v",
				readonly, permission, launch, grant, grantOK, readonlyGrant, err, wantOK)
		}
		if err != nil && !errors.Is(err, ErrExecutionPermissionChanged) {
			t.Fatalf("unexpected error kind: %v", err)
		}
	})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
