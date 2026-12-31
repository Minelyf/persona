package permconfirm_test

import (
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/task/permconfirm"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestReadonlyGrantRebindsWritableRoleAndIsolatedWorkspace(t *testing.T) {
	grant := db.TodoDecisionRow{
		ID: "dec_review", SourceMachine: "box", ExecutionMode: proto.ModeBypass,
		ExecutionWorkspace: "/code/app", ExecutionRole: "review",
		ExecutionLauncher: "claude", ExecutionHost: "herdr", ExecutionAgent: "claude",
	}
	for _, tc := range []struct {
		name, cwd, mode, existing string
		readonlyGrant, isolated   bool
		wantErr                   bool
	}{
		{name: "same existing workspace", cwd: "/code/app", mode: assistantwire.WorkspaceModeExisting, existing: "/code/app", readonlyGrant: true},
		{name: "new isolated worktree", cwd: "/code/app", mode: assistantwire.WorkspaceModeNew, readonlyGrant: true},
		{name: "new isolated worktree on another source", cwd: "/code/other", mode: assistantwire.WorkspaceModeNew, readonlyGrant: true},
		{name: "scratch isolated workspace", cwd: "", mode: assistantwire.WorkspaceModeScratch, readonlyGrant: true},
		{name: "space isolated workspace", cwd: "", mode: assistantwire.WorkspaceModeSpace, readonlyGrant: true},
		{name: "readonly grant cannot move an existing checkout", cwd: "/code/other", mode: assistantwire.WorkspaceModeExisting, existing: "/code/other", readonlyGrant: true, wantErr: true},
		{name: "ordinary grant still pins the workspace", cwd: "/code/app", mode: assistantwire.WorkspaceModeNew, readonlyGrant: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := tc.cwd
			workspace := &assistantwire.TaskWorkspace{Mode: tc.mode, Existing: tc.existing}
			err := permconfirm.BindWorkspace(grant, "/home/user", "", "claude", "herdr", "dev", tc.cwd, "box", proto.ModeBypass, "", func(a, b string) bool { return a == b }, &cwd, &workspace, tc.readonlyGrant, nil)
			if tc.wantErr != errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
				t.Fatalf("BindWorkspace = %v, wantErr=%v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			machine, policy, tier, launcher, decisionID, source, permission := "", "", "dev", "", "", "", ""
			var caller *string
			var approved, preserve bool
			permconfirm.BindGrantFields(grant, tc.readonlyGrant, &machine, &policy, &tier, &launcher, &decisionID, &source, &permission, &caller, &approved, &preserve, "fixed")
			if tier != "dev" || machine != "box" || permission != proto.ModeBypass || decisionID != grant.ID || caller == nil || *caller != proto.ModeBypass || !approved || !preserve {
				t.Fatalf("bound fields: machine=%q tier=%q permission=%q decision=%q caller=%v approved=%v preserve=%v", machine, tier, permission, decisionID, caller, approved, preserve)
			}
		})
	}
}

func TestBindGrantFieldsPinsOrdinaryRole(t *testing.T) {
	grant := db.TodoDecisionRow{ID: "dec_dev", SourceMachine: "box", ExecutionMode: proto.ModeDefault, ExecutionRole: "dev", ExecutionLauncher: "claude"}
	machine, policy, tier, launcher, decisionID, source, permission := "", "", "other", "", "", "", ""
	var caller *string
	var approved, preserve bool
	permconfirm.BindGrantFields(grant, false, &machine, &policy, &tier, &launcher, &decisionID, &source, &permission, &caller, &approved, &preserve, "fixed")
	if tier != "dev" {
		t.Fatalf("ordinary grant tier = %q, want dev", tier)
	}
}

func TestValidateExecutionStartReadonlyGrantRole(t *testing.T) {
	grant := db.TodoDecisionRow{
		ID: "dec_review", SourceMachine: "box", ExecutionMode: proto.ModeBypass,
		ExecutionWorkspace: "/code/app", ExecutionRole: "review",
		ExecutionLauncher: "claude", ExecutionHost: "herdr", ExecutionAgent: "claude",
	}
	fit := models.StartAgent{Agent: "claude", Snapshot: "claude", Source: "zshrc"}
	devLaunch := assistantwire.ResolvedLaunchWire{Preset: "dev", LegacyLauncher: "claude", Host: "herdr", Capability: "full", LegacyMode: proto.ModeBypass}
	if err := permconfirm.ValidateExecutionStart(false, proto.ModeBypass, "box", "herdr", "box", grant.ID, devLaunch, fit, grant, true, true); err != nil {
		t.Fatalf("writable role rebind refused: %v", err)
	}
	if err := permconfirm.ValidateExecutionStart(false, proto.ModeBypass, "box", "herdr", "box", grant.ID, devLaunch, fit, grant, true, false); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("ordinary grant accepted another role: %v", err)
	}
	reviewLaunch := assistantwire.ResolvedLaunchWire{Preset: "review", LegacyLauncher: "claude", Host: "herdr", Capability: "readonly", LegacyMode: proto.ModeBypass}
	if err := permconfirm.ValidateExecutionStart(false, proto.ModeBypass, "box", "herdr", "box", grant.ID, reviewLaunch, fit, grant, true, true); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("read-only role launch accepted for execution: %v", err)
	}
	if err := permconfirm.ValidateExecutionStart(false, proto.ModeDefault, "box", "herdr", "box", grant.ID, devLaunch, fit, grant, true, true); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("mode drift accepted: %v", err)
	}
}

func TestPreResolvedWritableGrantAllowsIsolatedWorkspaceAndKeepsFullCapability(t *testing.T) {
	grant := db.TodoDecisionRow{
		ID: "dec_pre", SourceMachine: "box", ExecutionMode: proto.ModeBypass,
		ExecutionWorkspace: "/wt/app/task/todo_1", ExecutionRole: "dev",
		ExecutionLauncher: "claude", ExecutionHost: "herdr", ExecutionAgent: "claude",
	}
	cwd := "/code/app"
	workspace := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeNew}
	if err := permconfirm.BindWorkspace(grant, "/home/me", "", "claude", "herdr", "dev", cwd, "box", proto.ModeBypass, "full", func(a, b string) bool { return a == b }, &cwd, &workspace, false, nil); err != nil {
		t.Fatalf("pre-resolved isolated workspace refused: %v", err)
	}
	// The old repository workspace remains pinned for an ordinary grant.
	old := grant
	old.ExecutionWorkspace = "/code/app"
	cwd2 := "/code/app"
	workspace2 := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeNew}
	if err := permconfirm.BindWorkspace(old, "/home/me", "", "claude", "herdr", "dev", cwd2, "box", proto.ModeBypass, "full", func(a, b string) bool { return a == b }, &cwd2, &workspace2, false, nil); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("ordinary grant accepted a new workspace: %v", err)
	}
	// Full access keeps its full capability: the isolated workspace does not narrow it to workspace.
	cwd3 := "/code/app"
	workspace3 := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeNew}
	if err := permconfirm.BindWorkspace(grant, "/home/me", "", "claude", "herdr", "dev", cwd3, "box", proto.ModeBypass, "full", func(a, b string) bool { return a == b }, &cwd3, &workspace3, false, nil); err != nil {
		t.Fatalf("full capability rejected for pre-resolved workspace: %v", err)
	}
}

// A pre-resolved writable offer records the writable role and an isolated scratch workspace. Binding the continuation
// leaves the scratch task's empty cwd, and the admitted scratch path is the only launch directory its confirmed card
// accepts.
func TestPreResolvedScratchGrantBindsAdmittedWorkspace(t *testing.T) {
	const scratch = "/home/example/home/.persona/scratch/todo_1"
	grant := db.TodoDecisionRow{
		ID: "dec_pre_scratch", SourceMachine: "box", ExecutionMode: proto.ModeBypass,
		ExecutionWorkspace: scratch, ExecutionRole: "dev",
		ExecutionLauncher: "claude", ExecutionHost: "herdr", ExecutionAgent: "claude",
	}
	cwd := ""
	workspace := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeScratch}
	if err := permconfirm.BindWorkspace(grant, "/home/example/home", "", "claude", "herdr", "dev", cwd, "box", proto.ModeBypass, "", func(a, b string) bool { return a == b }, &cwd, &workspace, false, nil); err != nil {
		t.Fatalf("pre-resolved scratch grant refused: %v", err)
	}
	if cwd != "" || workspace.Mode != assistantwire.WorkspaceModeScratch {
		t.Fatalf("bound scratch workspace = cwd %q, workspace %+v", cwd, workspace)
	}
	preview := assistantwire.TaskPermissionPreview{Effective: proto.ModeBypass, Workspace: scratch, RoleHandle: "dev"}
	resolved := &assistantwire.TaskWorkspaceResolved{Machine: "box", Path: scratch}
	params := map[string]any{"cwd": scratch, "permission_mode": proto.ModeBypass}
	if err := permconfirm.CheckLaunchParams(grant.ID, &preview, scratch, proto.ModeBypass, resolved, params); err != nil {
		t.Fatalf("admitted scratch launch refused: %v", err)
	}
	if err := permconfirm.CheckLaunchParams(grant.ID, &preview, "", proto.ModeBypass, resolved, params); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("pre-admission cwd accepted: %v", err)
	}
	drifted := map[string]any{"cwd": "/tmp/other", "permission_mode": proto.ModeBypass}
	if err := permconfirm.CheckLaunchParams(grant.ID, &preview, "/tmp/other", proto.ModeBypass, &assistantwire.TaskWorkspaceResolved{Machine: "box", Path: "/tmp/other"}, drifted); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("drifted scratch launch accepted: %v", err)
	}
}

// Ordinary /start without a PermissionConfirmation but bound to an ExecutionDecisionID must still fail closed when the
// admitted worktree differs from the approved grant workspace, and pass when it matches.
func TestCheckAdmittedWorkspaceRequiresAuthorizedTarget(t *testing.T) {
	const wt = "/wt/app/task/todo_1"
	grant := db.TodoDecisionRow{ID: "dec_ws", SourceMachine: "box", ExecutionMode: proto.ModeBypass,
		ExecutionWorkspace: wt, ExecutionRole: "dev", ExecutionLauncher: "claude", ExecutionAgent: "claude"}
	resolved := &assistantwire.TaskWorkspaceResolved{Machine: "box", Path: wt}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, nil, resolved, grant, true); err != nil {
		t.Fatalf("matching admitted worktree refused: %v", err)
	}
	other := &assistantwire.TaskWorkspaceResolved{Machine: "box", Path: "/wt/app/task/other"}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, nil, other, grant, true); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("mismatched admitted worktree accepted: %v", err)
	}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, nil, nil, grant, true); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("missing admitted workspace accepted: %v", err)
	}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, nil, resolved, grant, false); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("missing grant accepted: %v", err)
	}
	confirmation := &assistantwire.TaskPermissionPreview{Workspace: wt, Effective: proto.ModeBypass}
	if err := permconfirm.CheckAdmittedWorkspace("", confirmation, resolved, db.TodoDecisionRow{}, false); err != nil {
		t.Fatalf("matching confirmed worktree refused: %v", err)
	}
	if err := permconfirm.CheckAdmittedWorkspace("", confirmation, other, db.TodoDecisionRow{}, false); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("mismatched confirmed worktree accepted: %v", err)
	}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, confirmation, resolved, grant, true); err != nil {
		t.Fatalf("matching grant and confirmation refused: %v", err)
	}
	drifted := &assistantwire.TaskPermissionPreview{Workspace: "/wt/app/other", Effective: proto.ModeBypass}
	if err := permconfirm.CheckAdmittedWorkspace(grant.ID, drifted, resolved, grant, true); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("drifted confirmation accepted: %v", err)
	}
	cwd := wt
	workspace := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeNew}
	if err := permconfirm.BindWorkspace(grant, "/home/me", "", "claude", "", "dev", cwd, "box", proto.ModeBypass, "full", func(a, b string) bool { return a == b }, &cwd, &workspace, false, resolved); err != nil {
		t.Fatalf("admitted pre-resolved worktree refused: %v", err)
	}
	cwd2 := wt
	workspace2 := &assistantwire.TaskWorkspace{Mode: assistantwire.WorkspaceModeNew}
	if err := permconfirm.BindWorkspace(grant, "/home/me", "", "claude", "", "dev", cwd2, "box", proto.ModeBypass, "full", func(a, b string) bool { return a == b }, &cwd2, &workspace2, false, other); !errors.Is(err, permconfirm.ErrExecutionPermissionChanged) {
		t.Fatalf("mismatched admitted worktree bind accepted: %v", err)
	}
}
