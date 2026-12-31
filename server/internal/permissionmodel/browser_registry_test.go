package permissionmodel_test

import (
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/permissionmodel"
)

func TestAgentBrowserCanonicalDescriptors(t *testing.T) {
	t.Parallel()
	wantNames := []string{
		"agent.browser.machines",
		"agent.browser.look",
		"agent.browser.navigate",
		"agent.browser.run",
		"agent.browser.download",
		"agent.browser.secret_fill",
		"agent.browser.cookie_access",
		"agent.browser.policy_change",
	}
	if got := permissionmodel.AgentBrowserActionNames(); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("AgentBrowserActionNames() = %q, want %q", got, wantNames)
	}

	type wantDescriptor struct {
		tracks     []permissionmodel.CapabilityTrack
		subDomains []permissionmodel.SubDomain
		sideEffect permissionmodel.SideEffectClass
		targetKind permissionmodel.TargetKind
	}
	want := map[string]wantDescriptor{
		"agent.browser.machines": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice},
			sideEffect: permissionmodel.SideEffectRead,
			targetKind: permissionmodel.TargetKindGeneric,
		},
		"agent.browser.look": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice},
			sideEffect: permissionmodel.SideEffectRead,
			targetKind: permissionmodel.TargetKindGeneric,
		},
		"agent.browser.navigate": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice, permissionmodel.TrackOutwardPersonal},
			subDomains: []permissionmodel.SubDomain{permissionmodel.SubSpeakingAsOwner},
			sideEffect: permissionmodel.SideEffectOutward,
			targetKind: permissionmodel.TargetKindGeneric,
		},
		"agent.browser.run": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice, permissionmodel.TrackOutwardPersonal},
			subDomains: []permissionmodel.SubDomain{permissionmodel.SubSpeakingAsOwner},
			sideEffect: permissionmodel.SideEffectOutward,
			targetKind: permissionmodel.TargetKindGeneric,
		},
		"agent.browser.download": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice},
			sideEffect: permissionmodel.SideEffectWrite,
			targetKind: permissionmodel.TargetKindWorkspacePath,
		},
		"agent.browser.secret_fill": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice, permissionmodel.TrackCredentialsSovereignty},
			subDomains: []permissionmodel.SubDomain{permissionmodel.SubPasswordsLogin},
			sideEffect: permissionmodel.SideEffectCredential,
			targetKind: permissionmodel.TargetKindCredential,
		},
		"agent.browser.cookie_access": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackCredentialsSovereignty},
			subDomains: []permissionmodel.SubDomain{permissionmodel.SubPasswordsLogin},
			sideEffect: permissionmodel.SideEffectCredential,
			targetKind: permissionmodel.TargetKindCredential,
		},
		"agent.browser.policy_change": {
			tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackCredentialsSovereignty},
			subDomains: []permissionmodel.SubDomain{permissionmodel.SubPolicySettingsMutation},
			sideEffect: permissionmodel.SideEffectPolicyMutation,
			targetKind: permissionmodel.TargetKindSettings,
		},
	}

	descriptors := permissionmodel.AgentBrowserDescriptors()
	if len(descriptors) != len(wantNames) {
		t.Fatalf("AgentBrowserDescriptors() returned %d descriptors, want %d", len(descriptors), len(wantNames))
	}
	for i, d := range descriptors {
		if d.Name != wantNames[i] {
			t.Errorf("descriptor %d name = %q, want %q", i, d.Name, wantNames[i])
		}
		if err := permissionmodel.ValidateActionDescriptor(d); err != nil {
			t.Errorf("descriptor %q invalid: %v", d.Name, err)
		}
		w, ok := want[d.Name]
		if !ok {
			t.Errorf("unexpected descriptor %q", d.Name)
			continue
		}
		if !reflect.DeepEqual(d.Tracks, w.tracks) || !reflect.DeepEqual(d.SubDomains, w.subDomains) ||
			d.SideEffect != w.sideEffect || d.TargetKind != w.targetKind || d.HighRiskKind != permissionmodel.HighRiskNone {
			t.Errorf("descriptor %q = %+v, want %+v", d.Name, d, w)
		}
	}

	// Fresh copies per call: mutating names or descriptors must not affect later calls.
	names := permissionmodel.AgentBrowserActionNames()
	names[0] = "mutated"
	if permissionmodel.AgentBrowserActionNames()[0] != wantNames[0] {
		t.Fatal("AgentBrowserActionNames shares mutable state")
	}
	descriptors[0].Name = "mutated"
	descriptors[0].Tracks[0] = permissionmodel.TrackOutwardPersonal
	again := permissionmodel.AgentBrowserDescriptors()
	if again[0].Name != wantNames[0] || again[0].Tracks[0] != permissionmodel.TrackWorkspaceDevice {
		t.Fatalf("AgentBrowserDescriptors shares mutable state: %+v", again[0])
	}
}

func TestAgentBrowserRegistrationAndCompletenessGate(t *testing.T) {
	t.Parallel()
	var nilRegistry *permissionmodel.CapabilityRegistry
	if err := permissionmodel.RegisterAgentBrowserCapabilities(nilRegistry); err == nil {
		t.Fatal("RegisterAgentBrowserCapabilities accepted a nil registry")
	}

	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}
	if err := registry.AssertAllRegistered(permissionmodel.AgentBrowserActionNames()); err != nil {
		t.Fatalf("AssertAllRegistered after registration: %v", err)
	}
	for _, d := range permissionmodel.AgentBrowserDescriptors() {
		got, ok := registry.Lookup(d.Name)
		if !ok || !reflect.DeepEqual(got, d) {
			t.Errorf("Lookup(%q) = %+v, %v; want %+v, true", d.Name, got, ok, d)
		}
	}

	// Omitting any canonical action must fail AssertAllRegistered.
	all := permissionmodel.AgentBrowserDescriptors()
	for i := range all {
		partial := make([]permissionmodel.ActionDescriptor, 0, len(all)-1)
		partial = append(partial, all[:i]...)
		partial = append(partial, all[i+1:]...)
		r := mustRegistry(t, partial...)
		if err := r.AssertAllRegistered(permissionmodel.AgentBrowserActionNames()); err == nil {
			t.Errorf("AssertAllRegistered accepted registry missing %q", all[i].Name)
		}
	}
}

func TestAgentBrowserDefaultDenyAndUnregistered(t *testing.T) {
	t.Parallel()
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}

	unknown := ownerRequest("agent.browser.unknown")
	res := evaluate(t, unknown, permissionmodel.DeveloperVelocityPreset(), registry)
	if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyUnregisteredAction {
		t.Fatalf("unknown action result = %+v, want deny_unregistered_action", res)
	}

	for _, action := range permissionmodel.AgentBrowserActionNames() {
		req := ownerRequest(action)
		res = evaluate(t, req, permissionmodel.DefaultPolicy(), nil)
		if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyNilRegistry || !res.RequiresAudit {
			t.Errorf("nil registry %q = %+v, want deny_nil_registry audited", action, res)
		}
		agentRes := permissionmodel.EvaluateAgentBrowser(req, permissionmodel.DefaultPolicy(), nil)
		if agentRes.Outcome != permissionmodel.OutcomeDeny || !agentRes.RequiresAudit {
			t.Errorf("EvaluateAgentBrowser nil registry %q = %+v, want deny audited", action, agentRes)
		}
	}

	all := permissionmodel.AgentBrowserDescriptors()
	for i, omitted := range all {
		partial := make([]permissionmodel.ActionDescriptor, 0, len(all)-1)
		partial = append(partial, all[:i]...)
		partial = append(partial, all[i+1:]...)
		r := mustRegistry(t, partial...)
		res := evaluate(t, ownerRequest(omitted.Name), permissionmodel.FullCustodyPreset(), r)
		if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyUnregisteredAction {
			t.Errorf("omitted %q = %+v, want deny_unregistered_action", omitted.Name, res)
		}
	}

	// A broader registry must not widen the standalone Agent browser surface.
	custom := readAction("custom.read")
	registryWithCustom := mustRegistry(t, append(all, custom)...)
	res = permissionmodel.EvaluateAgentBrowser(ownerRequest("custom.read"), permissionmodel.FullCustodyPreset(), registryWithCustom)
	if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyAgentBrowserUnregistered || !res.RequiresAudit {
		t.Fatalf("non-browser action through EvaluateAgentBrowser = %+v, want deny_agent_browser_unregistered_action audited", res)
	}
}

func TestAgentBrowserEvaluatePresetTriggerMatrix(t *testing.T) {
	t.Parallel()
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}

	type want struct {
		outcome permissionmodel.Outcome
		reason  permissionmodel.ReasonCode
		track   permissionmodel.CapabilityTrack
		audit   bool
	}
	type row struct {
		preset     permissionmodel.PresetName
		action     string
		owner      want
		automation want
		external   want
	}
	ws := permissionmodel.TrackWorkspaceDevice
	out := permissionmodel.TrackOutwardPersonal
	cred := permissionmodel.TrackCredentialsSovereignty
	allow := permissionmodel.OutcomeAllow
	allowAudit := permissionmodel.OutcomeAllowAudit
	confirm := permissionmodel.OutcomeConfirm
	isolate := permissionmodel.OutcomeIsolate
	deny := permissionmodel.OutcomeDeny

	readWorkspace := want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, false}
	rows := []row{
		// strict_control
		{permissionmodel.PresetStrictControl, "agent.browser.machines",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, ws, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.look",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, ws, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.navigate",
			want{confirm, permissionmodel.ReasonConfirmWorkspaceAction, ws, true}, want{confirm, permissionmodel.ReasonConfirmWorkspaceAction, ws, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, ws, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.run",
			want{confirm, permissionmodel.ReasonConfirmWorkspaceAction, ws, true}, want{confirm, permissionmodel.ReasonConfirmWorkspaceAction, ws, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, ws, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.download",
			want{confirm, permissionmodel.ReasonConfirmWorkspaceWrite, ws, true}, want{confirm, permissionmodel.ReasonConfirmWorkspaceWrite, ws, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, ws, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.secret_fill",
			want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, cred, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.cookie_access",
			want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyExternalIgnored, cred, true}},
		{permissionmodel.PresetStrictControl, "agent.browser.policy_change",
			want{isolate, permissionmodel.ReasonIsolatePolicyOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}},

		// developer_velocity
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.machines",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.look",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.navigate",
			want{confirm, permissionmodel.ReasonConfirmPersonalAsk, out, true}, want{confirm, permissionmodel.ReasonConfirmPersonalAsk, out, true}, want{deny, permissionmodel.ReasonDenyExternalReadOnlyDraft, out, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.run",
			want{confirm, permissionmodel.ReasonConfirmPersonalAsk, out, true}, want{confirm, permissionmodel.ReasonConfirmPersonalAsk, out, true}, want{deny, permissionmodel.ReasonDenyExternalReadOnlyDraft, out, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.download",
			want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{deny, permissionmodel.ReasonDenyExternalReadOnlyDraft, ws, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.secret_fill",
			want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyExternalReadOnlyDraft, cred, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.cookie_access",
			want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{isolate, permissionmodel.ReasonIsolateCredentialOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyExternalReadOnlyDraft, cred, true}},
		{permissionmodel.PresetDeveloperVelocity, "agent.browser.policy_change",
			want{isolate, permissionmodel.ReasonIsolatePolicyOwnerIsolated, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}},

		// full_custody
		{permissionmodel.PresetFullCustody, "agent.browser.machines",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.look",
			readWorkspace, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}, want{allow, permissionmodel.ReasonAllowWorkspaceRead, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.navigate",
			want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.run",
			want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.download",
			want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.secret_fill",
			want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}, want{allowAudit, permissionmodel.ReasonAllowWorkspaceFullAccess, ws, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.cookie_access",
			want{allowAudit, permissionmodel.ReasonAllowFullDelegation, cred, true}, want{allowAudit, permissionmodel.ReasonAllowFullDelegation, cred, true}, want{allowAudit, permissionmodel.ReasonAllowFullDelegation, cred, true}},
		{permissionmodel.PresetFullCustody, "agent.browser.policy_change",
			want{allowAudit, permissionmodel.ReasonAllowPolicyFullDelegationAudited, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}, want{deny, permissionmodel.ReasonDenyPolicyMutationTrigger, cred, true}},
	}

	triggers := []struct {
		name   string
		source permissionmodel.TriggerSource
		pick   func(row) want
	}{
		{"owner_direct", permissionmodel.TriggerOwnerDirect, func(r row) want { return r.owner }},
		{"automation_rule", permissionmodel.TriggerAutomationRule, func(r row) want { return r.automation }},
		{"external_untrusted", permissionmodel.TriggerExternalUntrusted, func(r row) want { return r.external }},
	}

	seen := map[string]int{}
	for _, tc := range rows {
		for _, trigger := range triggers {
			policy := mustPreset(t, tc.preset)
			if trigger.source == permissionmodel.TriggerAutomationRule {
				policy.Trigger.AutomationRules = []permissionmodel.AutomationRuleSpec{{
					ID:              "browser-matrix",
					Source:          "*",
					AllowedActions:  permissionmodel.AgentBrowserActionNames(),
					TargetAllowlist: []string{"*"},
				}}
			}
			req := permissionmodel.EvalRequest{
				Trigger: permissionmodel.TriggerContext{Source: trigger.source},
				Action:  tc.action,
				Target:  "https://app.example.com",
			}
			res := evaluate(t, req, policy, registry)
			w := trigger.pick(tc)
			label := string(tc.preset) + "/" + tc.action + "/" + trigger.name
			if res.Outcome != w.outcome || res.ReasonCode != w.reason || res.StrictestTrack != w.track ||
				res.RequiresAudit != w.audit || res.StepUpRequired || res.EffectiveCeiling != res.Outcome {
				t.Errorf("%s = %+v, want outcome=%s reason=%s track=%s audit=%v stepUp=false effective=outcome",
					label, res, w.outcome, w.reason, w.track, w.audit)
			}
			if trigger.source == permissionmodel.TriggerAutomationRule &&
				tc.preset == permissionmodel.PresetDeveloperVelocity &&
				tc.action != permissionmodel.AgentBrowserActionPolicyChange {
				if res.MatchedRuleID != "browser-matrix" {
					t.Errorf("%s MatchedRuleID = %q, want %q", label, res.MatchedRuleID, "browser-matrix")
				}
			} else if res.MatchedRuleID != "" {
				t.Errorf("%s MatchedRuleID = %q, want empty", label, res.MatchedRuleID)
			}
			seen[label]++
		}
	}
	for _, preset := range permissionmodel.PresetNames() {
		for _, action := range permissionmodel.AgentBrowserActionNames() {
			for _, trigger := range triggers {
				label := string(preset) + "/" + action + "/" + trigger.name
				if seen[label] != 1 {
					t.Errorf("matrix covered %s %d times, want 1", label, seen[label])
				}
			}
		}
	}
}

func mustPreset(t *testing.T, name permissionmodel.PresetName) permissionmodel.Policy {
	t.Helper()
	p, ok := permissionmodel.Preset(name)
	if !ok {
		t.Fatalf("Preset(%q) not found", name)
	}
	return p
}

func TestAgentBrowserBlockedActionsFailClosed(t *testing.T) {
	t.Parallel()
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}
	blocked := []string{
		permissionmodel.AgentBrowserActionCookieAccess,
		permissionmodel.AgentBrowserActionPolicyChange,
	}
	// Full custody owner_direct is the widest generic evaluation; the standalone Agent helper
	// must still deny both blocked actions.
	widest := permissionmodel.FullCustodyPreset()
	for _, action := range blocked {
		plain := evaluate(t, ownerRequest(action), widest, registry)
		if plain.Outcome != permissionmodel.OutcomeAllowAudit {
			t.Fatalf("generic Evaluate full_custody owner_direct %q = %+v, want allow_audit", action, plain)
		}
		for _, preset := range permissionmodel.PresetNames() {
			for _, trigger := range []permissionmodel.TriggerSource{
				permissionmodel.TriggerOwnerDirect,
				permissionmodel.TriggerAutomationRule,
				permissionmodel.TriggerExternalUntrusted,
			} {
				for _, inherited := range []permissionmodel.Outcome{
					"", permissionmodel.OutcomeAllow, permissionmodel.OutcomeAllowAudit,
					permissionmodel.OutcomeConfirm, permissionmodel.OutcomeIsolate, permissionmodel.OutcomeDeny,
				} {
					req := permissionmodel.EvalRequest{
						Trigger:          permissionmodel.TriggerContext{Source: trigger},
						Action:           action,
						Target:           "https://app.example.com",
						InheritedCeiling: inherited,
					}
					res := permissionmodel.EvaluateAgentBrowser(req, mustPreset(t, preset), registry)
					if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyAgentBrowserBlocked ||
						res.StrictestTrack != permissionmodel.TrackCredentialsSovereignty || !res.RequiresAudit ||
						res.TriggerCeiling != permissionmodel.OutcomeDeny || res.EffectiveCeiling != permissionmodel.OutcomeDeny ||
						res.StepUpRequired {
						t.Errorf("EvaluateAgentBrowser(%s, %s, %s, inherited=%q) = %+v, want audited fail-closed deny",
							action, preset, trigger, inherited, res)
					}
				}
			}
		}
	}
}

func TestAgentBrowserPolicyChangeNonOwnerDeniedWithAudit(t *testing.T) {
	t.Parallel()
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}
	for _, preset := range permissionmodel.PresetNames() {
		for _, trigger := range []permissionmodel.TriggerSource{
			permissionmodel.TriggerAutomationRule,
			permissionmodel.TriggerExternalUntrusted,
		} {
			req := permissionmodel.EvalRequest{
				Trigger: permissionmodel.TriggerContext{Source: trigger},
				Action:  permissionmodel.AgentBrowserActionPolicyChange,
				Target:  "https://app.example.com",
			}
			res := evaluate(t, req, mustPreset(t, preset), registry)
			if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyPolicyMutationTrigger ||
				!res.RequiresAudit || res.TriggerCeiling != permissionmodel.OutcomeDeny ||
				res.EffectiveCeiling != permissionmodel.OutcomeDeny ||
				res.StrictestTrack != permissionmodel.TrackCredentialsSovereignty {
				t.Errorf("policy_change %s/%s = %+v, want deny_policy_mutation_trigger audited", preset, trigger, res)
			}
		}
	}
}

func TestAgentBrowserCompoundDescriptors(t *testing.T) {
	t.Parallel()
	run := permissionmodel.ActionDescriptor{
		Name:       permissionmodel.AgentBrowserActionRun,
		Tracks:     []permissionmodel.CapabilityTrack{permissionmodel.TrackWorkspaceDevice, permissionmodel.TrackOutwardPersonal},
		SubDomains: []permissionmodel.SubDomain{permissionmodel.SubSpeakingAsOwner},
		SideEffect: permissionmodel.SideEffectOutward,
		TargetKind: permissionmodel.TargetKindGeneric,
	}
	withSub := func(extra ...permissionmodel.SubDomain) permissionmodel.ActionDescriptor {
		d := run
		d.Tracks = append([]permissionmodel.CapabilityTrack(nil), run.Tracks...)
		d.SubDomains = append(append([]permissionmodel.SubDomain(nil), run.SubDomains...), extra...)
		return d
	}
	owner := permissionmodel.EvalRequest{
		Trigger: permissionmodel.TriggerContext{Source: permissionmodel.TriggerOwnerDirect},
		Action:  permissionmodel.AgentBrowserActionRun,
		Target:  "https://app.example.com",
	}

	moneyDisabled := mustPreset(t, permissionmodel.PresetDeveloperVelocity)
	moneyDisabled = setPersonalTier(moneyDisabled, permissionmodel.OutwardMoneySpending, permissionmodel.PersonalDisabled)
	res := evaluate(t, owner, moneyDisabled, mustRegistry(t, withSub(permissionmodel.SubMoneySpending)))
	if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyPersonalDisabled ||
		res.StrictestTrack != permissionmodel.TrackOutwardPersonal {
		t.Fatalf("run + money_spending disabled = %+v, want deny_personal_disabled", res)
	}

	healthDisabled := mustPreset(t, permissionmodel.PresetDeveloperVelocity)
	healthDisabled = setPersonalTier(healthDisabled, permissionmodel.OutwardHealthPrivacy, permissionmodel.PersonalDisabled)
	res = evaluate(t, owner, healthDisabled, mustRegistry(t, withSub(permissionmodel.SubHealthPrivacy)))
	if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyPersonalDisabled {
		t.Fatalf("run + health_privacy disabled = %+v, want deny_personal_disabled", res)
	}

	credentialDisabled := mustPreset(t, permissionmodel.PresetDeveloperVelocity)
	credentialDisabled.Credentials.PasswordsLogin = permissionmodel.CredentialDomainPolicy{Tier: permissionmodel.CredentialDisabled}
	credentialRun := withSub(permissionmodel.SubPasswordsLogin)
	credentialRun.Tracks = append(credentialRun.Tracks, permissionmodel.TrackCredentialsSovereignty)
	credentialRun.SideEffect = permissionmodel.SideEffectCredential
	res = evaluate(t, owner, credentialDisabled, mustRegistry(t, credentialRun))
	if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyCredentialDisabled ||
		res.StrictestTrack != permissionmodel.TrackCredentialsSovereignty {
		t.Fatalf("run + passwords_login disabled = %+v, want deny_credential_disabled", res)
	}

	// All browser.run compound tracks together: the strictest touched track wins.
	allTracks := withSub(permissionmodel.SubMoneySpending, permissionmodel.SubHealthPrivacy, permissionmodel.SubPasswordsLogin)
	allTracks.Tracks = []permissionmodel.CapabilityTrack{
		permissionmodel.TrackWorkspaceDevice,
		permissionmodel.TrackOutwardPersonal,
		permissionmodel.TrackCredentialsSovereignty,
	}
	allTracks.SideEffect = permissionmodel.SideEffectCredential
	res = evaluate(t, owner, mustPreset(t, permissionmodel.PresetDeveloperVelocity), mustRegistry(t, allTracks))
	if res.Outcome != permissionmodel.OutcomeIsolate ||
		res.ReasonCode != permissionmodel.ReasonIsolateCredentialOwnerIsolated ||
		res.StrictestTrack != permissionmodel.TrackCredentialsSovereignty {
		t.Fatalf("run + all compound tracks = %+v, want isolate_credential_owner_isolated", res)
	}

	// Step-up from one tied sub-domain must survive the tie at the winning rank.
	stepUp := mustPreset(t, permissionmodel.PresetDeveloperVelocity)
	stepUp.Personal.SpeakingAsOwner = permissionmodel.PersonalDomainPolicy{
		Tier:  permissionmodel.PersonalAutoWithinScope,
		Scope: permissionmodel.ScopeLimits{},
	}
	stepUp.Personal.MoneySpending = permissionmodel.PersonalDomainPolicy{Tier: permissionmodel.PersonalAskEveryTime}
	res = evaluate(t, owner, stepUp, mustRegistry(t, withSub(permissionmodel.SubMoneySpending)))
	if res.Outcome != permissionmodel.OutcomeConfirm || !res.StepUpRequired {
		t.Fatalf("run + speaking_as_owner out-of-scope tie = %+v, want confirm with StepUpRequired", res)
	}
	if res.StrictestTrack != permissionmodel.TrackOutwardPersonal {
		t.Fatalf("run + speaking_as_owner tie track = %q, want outward_personal", res.StrictestTrack)
	}
}

func TestAgentBrowserInheritedCeilingIsMonotonic(t *testing.T) {
	t.Parallel()
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}
	inheritedValues := []permissionmodel.Outcome{
		"",
		permissionmodel.OutcomeAllow,
		permissionmodel.OutcomeAllowAudit,
		permissionmodel.OutcomeConfirm,
		permissionmodel.OutcomeIsolate,
		permissionmodel.OutcomeDeny,
		"bogus",
	}
	for _, preset := range permissionmodel.PresetNames() {
		for _, action := range permissionmodel.AgentBrowserActionNames() {
			for _, trigger := range []permissionmodel.TriggerSource{
				permissionmodel.TriggerOwnerDirect,
				permissionmodel.TriggerAutomationRule,
				permissionmodel.TriggerExternalUntrusted,
			} {
				policy := mustPreset(t, preset)
				policy.Trigger.AutomationRules = []permissionmodel.AutomationRuleSpec{{
					ID:              "browser-matrix",
					Source:          "*",
					AllowedActions:  permissionmodel.AgentBrowserActionNames(),
					TargetAllowlist: []string{"*"},
				}}
				baseReq := permissionmodel.EvalRequest{
					Trigger: permissionmodel.TriggerContext{Source: trigger},
					Action:  action,
					Target:  "https://app.example.com",
				}
				base := evaluate(t, baseReq, policy, registry)
				for _, inherited := range inheritedValues {
					req := baseReq
					req.InheritedCeiling = inherited
					res := evaluate(t, req, policy, registry)
					if res.EffectiveCeiling != res.Outcome {
						t.Errorf("%s/%s/%s inherited=%q effective %q != outcome %q", preset, action, trigger, inherited, res.EffectiveCeiling, res.Outcome)
					}
					if testRank(res.Outcome) < testRank(base.Outcome) {
						t.Errorf("%s/%s/%s inherited=%q amplified %q -> %q", preset, action, trigger, inherited, base.Outcome, res.Outcome)
					}
					if inherited == "" {
						if !reflect.DeepEqual(res, base) {
							t.Errorf("%s/%s/%s empty inherited changed result %+v -> %+v", preset, action, trigger, base, res)
						}
						continue
					}
					if inherited == "bogus" {
						if res.Outcome != permissionmodel.OutcomeDeny || !res.RequiresAudit {
							t.Errorf("%s/%s/%s invalid inherited = %+v, want audited deny", preset, action, trigger, res)
						}
						if testRank(base.Outcome) < testRank(permissionmodel.OutcomeDeny) {
							if res.ReasonCode != permissionmodel.ReasonDenyInheritedCeiling {
								t.Errorf("%s/%s/%s invalid inherited reason = %q, want deny_inherited_ceiling", preset, action, trigger, res.ReasonCode)
							}
						} else if res.ReasonCode != base.ReasonCode {
							t.Errorf("%s/%s/%s invalid inherited changed already-denied reason %q -> %q", preset, action, trigger, base.ReasonCode, res.ReasonCode)
						}
						continue
					}
					if testRank(res.Outcome) < testRank(inherited) {
						t.Errorf("%s/%s/%s inherited=%q weakened to %q", preset, action, trigger, inherited, res.Outcome)
					}
				}
			}
		}
	}
}
