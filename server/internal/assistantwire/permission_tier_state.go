package assistantwire

// PermissionTier is the canonical four-tier global permission level projected on the wire.
type PermissionTier string

const (
	PermissionTierDefault     PermissionTier = "default"
	PermissionTierAcceptEdits PermissionTier = "acceptEdits"
	PermissionTierAuto        PermissionTier = "auto"
	PermissionTierFullAccess  PermissionTier = "bypassPermissions"
)

// Valid reports whether t is one of the four canonical permission tiers.
func (t PermissionTier) Valid() bool {
	switch t {
	case PermissionTierDefault, PermissionTierAcceptEdits, PermissionTierAuto, PermissionTierFullAccess:
		return true
	}
	return false
}

// AssistantOrchestrationPolicy is the assistant orchestration policy in force.
type AssistantOrchestrationPolicy string

const (
	AssistantPolicyGuided     AssistantOrchestrationPolicy = "guided"
	AssistantPolicyAutonomous AssistantOrchestrationPolicy = "autonomous"
)

// Valid reports whether p is guided or autonomous.
func (p AssistantOrchestrationPolicy) Valid() bool {
	return p == AssistantPolicyGuided || p == AssistantPolicyAutonomous
}

// LegacyAgentPermissionMode is the stored legacy default_permission_mode value projected for migration.
type LegacyAgentPermissionMode string

const (
	LegacyAgentModeNone              LegacyAgentPermissionMode = ""
	LegacyAgentModeDefault           LegacyAgentPermissionMode = "default"
	LegacyAgentModeAcceptEdits       LegacyAgentPermissionMode = "acceptEdits"
	LegacyAgentModePlan              LegacyAgentPermissionMode = "plan"
	LegacyAgentModeAuto              LegacyAgentPermissionMode = "auto"
	LegacyAgentModeBypassPermissions LegacyAgentPermissionMode = "bypassPermissions"
)

// Valid reports whether m is a known legacy agent permission mode or unset.
func (m LegacyAgentPermissionMode) Valid() bool {
	switch m {
	case LegacyAgentModeNone, LegacyAgentModeDefault, LegacyAgentModeAcceptEdits, LegacyAgentModePlan, LegacyAgentModeAuto, LegacyAgentModeBypassPermissions:
		return true
	}
	return false
}

// PermissionTierMigrationHintKey is the i18n key of the plain-language reconciliation hint shown to owners.
const PermissionTierMigrationHintKey = "assistant-profile.permission_tier_migration_hint"

// PermissionState is the single server-derived permission and orchestration state projected on /assistant and
// /model-config. It separates the stored explicit tier from the effective tier, flags legacy drift that needs owner
// reconciliation, and reports the legacy agent mode and effective assistant policy without guessing from field presence.
type PermissionState struct {
	PermissionTierExplicit bool
	EffectiveTier          PermissionTier
	LegacyMixed            bool
	ReconciliationRequired bool
	LegacyAgentMode        LegacyAgentPermissionMode
	AssistantPolicy        AssistantOrchestrationPolicy
}

// PermissionStateView is the wire projection of PermissionState on the assistant view. Embedding it flattens its
// fields into the parent JSON object.
type PermissionStateView struct {
	PermissionTierExplicit      bool                         `json:"permission_tier_explicit"`
	EffectiveTier               PermissionTier               `json:"effective_tier"`
	LegacyMixed                 bool                         `json:"legacy_mixed"`
	ReconciliationRequired      bool                         `json:"reconciliation_required"`
	LegacyAgentMode             LegacyAgentPermissionMode    `json:"legacy_agent_mode"`
	AssistantPolicy             AssistantOrchestrationPolicy `json:"assistant_policy"`
	PermissionTierMigrationHint string                       `json:"permission_tier_migration_hint,omitempty"`
}

// View returns the wire projection with the owner-facing migration hint.
func (s PermissionState) View(hint string) PermissionStateView {
	return PermissionStateView{
		PermissionTierExplicit: s.PermissionTierExplicit, EffectiveTier: s.EffectiveTier, LegacyMixed: s.LegacyMixed,
		ReconciliationRequired: s.ReconciliationRequired, LegacyAgentMode: s.LegacyAgentMode,
		AssistantPolicy: s.AssistantPolicy, PermissionTierMigrationHint: hint,
	}
}
