package permissionmodel

import "errors"

// Canonical action names for standalone coding Agent browser calls (RFC #51834).
const (
	AgentBrowserActionMachines     = "agent.browser.machines"
	AgentBrowserActionLook         = "agent.browser.look"
	AgentBrowserActionNavigate     = "agent.browser.navigate"
	AgentBrowserActionRun          = "agent.browser.run"
	AgentBrowserActionDownload     = "agent.browser.download"
	AgentBrowserActionSecretFill   = "agent.browser.secret_fill"
	AgentBrowserActionCookieAccess = "agent.browser.cookie_access"
	AgentBrowserActionPolicyChange = "agent.browser.policy_change"
)

// AgentBrowserActionNames returns the eight canonical agent.browser.* action names in RFC order.
// The returned slice is a fresh copy the caller may retain or mutate.
func AgentBrowserActionNames() []string {
	return []string{
		AgentBrowserActionMachines,
		AgentBrowserActionLook,
		AgentBrowserActionNavigate,
		AgentBrowserActionRun,
		AgentBrowserActionDownload,
		AgentBrowserActionSecretFill,
		AgentBrowserActionCookieAccess,
		AgentBrowserActionPolicyChange,
	}
}

// AgentBrowserDescriptors returns the canonical capability descriptors for the eight
// agent.browser.* actions. Every call returns fresh descriptors, so mutating the result does not
// affect later calls or registrations.
//
// The descriptors are classified conservatively:
//   - navigate and run carry the outward side effect because arbitrary page interaction can submit
//     forms or call fetch() under the owner's session; only look is classified as read.
//   - run is registered with its base speaking_as_owner sub-domain. A caller whose domain
//     classifier also identifies money_spending, health_privacy, or credentials_sovereignty
//     composes an explicit compound descriptor with those additional sub-domains (and track
//     credentials_sovereignty when passwords_login is added); Evaluate takes the strictest
//     touched track across the compound action.
//   - cookie_access and policy_change are registered for defense-in-depth and are denied by
//     EvaluateAgentBrowser for every standalone Agent trigger.
func AgentBrowserDescriptors() []ActionDescriptor {
	return []ActionDescriptor{
		{
			Name:       AgentBrowserActionMachines,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice},
			SideEffect: SideEffectRead,
			TargetKind: TargetKindGeneric,
		},
		{
			Name:       AgentBrowserActionLook,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice},
			SideEffect: SideEffectRead,
			TargetKind: TargetKindGeneric,
		},
		{
			Name:       AgentBrowserActionNavigate,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice, TrackOutwardPersonal},
			SubDomains: []SubDomain{SubSpeakingAsOwner},
			SideEffect: SideEffectOutward,
			TargetKind: TargetKindGeneric,
		},
		{
			Name:       AgentBrowserActionRun,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice, TrackOutwardPersonal},
			SubDomains: []SubDomain{SubSpeakingAsOwner},
			SideEffect: SideEffectOutward,
			TargetKind: TargetKindGeneric,
		},
		{
			Name:       AgentBrowserActionDownload,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice},
			SideEffect: SideEffectWrite,
			TargetKind: TargetKindWorkspacePath,
		},
		{
			Name:       AgentBrowserActionSecretFill,
			Tracks:     []CapabilityTrack{TrackWorkspaceDevice, TrackCredentialsSovereignty},
			SubDomains: []SubDomain{SubPasswordsLogin},
			SideEffect: SideEffectCredential,
			TargetKind: TargetKindCredential,
		},
		{
			Name:       AgentBrowserActionCookieAccess,
			Tracks:     []CapabilityTrack{TrackCredentialsSovereignty},
			SubDomains: []SubDomain{SubPasswordsLogin},
			SideEffect: SideEffectCredential,
			TargetKind: TargetKindCredential,
		},
		{
			Name:       AgentBrowserActionPolicyChange,
			Tracks:     []CapabilityTrack{TrackCredentialsSovereignty},
			SubDomains: []SubDomain{SubPolicySettingsMutation},
			SideEffect: SideEffectPolicyMutation,
			TargetKind: TargetKindSettings,
		},
	}
}

// RegisterAgentBrowserCapabilities validates and registers all eight canonical agent.browser.*
// descriptors in r. It fails without registering a partial set when r is nil or a descriptor is
// invalid.
func RegisterAgentBrowserCapabilities(r *CapabilityRegistry) error {
	if r == nil {
		return errors.New("permissionmodel: nil capability registry")
	}
	descriptors := AgentBrowserDescriptors()
	for _, d := range descriptors {
		if err := ValidateActionDescriptor(d); err != nil {
			return err
		}
	}
	for _, d := range descriptors {
		if err := r.Register(d); err != nil {
			return err
		}
	}
	return nil
}

func isAgentBrowserAction(name string) bool {
	switch name {
	case AgentBrowserActionMachines, AgentBrowserActionLook, AgentBrowserActionNavigate,
		AgentBrowserActionRun, AgentBrowserActionDownload, AgentBrowserActionSecretFill,
		AgentBrowserActionCookieAccess, AgentBrowserActionPolicyChange:
		return true
	}
	return false
}

func isAgentBrowserBlockedAction(name string) bool {
	switch name {
	case AgentBrowserActionCookieAccess, AgentBrowserActionPolicyChange:
		return true
	}
	return false
}

// EvaluateAgentBrowser evaluates one browser call made by a standalone coding Agent (RFC #51834).
// It fails closed on the browser surface itself before delegating to Evaluate:
//   - an action outside AgentBrowserActionNames is denied with ReasonDenyAgentBrowserUnregistered,
//     even if a broader registry contains it;
//   - cookie_access and policy_change are always denied with ReasonDenyAgentBrowserBlocked and
//     RequiresAudit, regardless of trigger source, preset, or inherited ceiling.
//
// Every other canonical action is evaluated by Evaluate unchanged. EvaluateAgentBrowser is pure
// and performs no I/O.
func EvaluateAgentBrowser(req EvalRequest, policy Policy, registry *CapabilityRegistry) EvalResult {
	if !isAgentBrowserAction(req.Action) {
		return earlyDeny(ReasonDenyAgentBrowserUnregistered, "")
	}
	if isAgentBrowserBlockedAction(req.Action) {
		return earlyDeny(ReasonDenyAgentBrowserBlocked, TrackCredentialsSovereignty)
	}
	return Evaluate(req, policy, registry)
}
