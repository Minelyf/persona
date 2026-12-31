package dispatchcap

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"pgregory.net/rapid"
)

// The projected permission state is canonical, fail-closed, and never escalates legacy bypassPermissions with
// non-autonomous orchestration. Legacy mixed states stay visible and require reconciliation; explicit aligned states
// need none; explicit drift requires reconciliation; the legacy agent mode is a closed wire enum.
func TestRapidGlobalPermissionStateInvariants(t *testing.T) {
	statePool := []string{"", " ", "default", "acceptEdits", "auto", "bypassPermissions", "plan", "guided", "model_led", "autonomous", "AUTONOMOUS", "unknown"}
	drawOpt := func(t *rapid.T, name string) *bool {
		switch rapid.IntRange(0, 2).Draw(t, name) {
		case 0:
			return nil
		case 1:
			v := false
			return &v
		default:
			v := true
			return &v
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		explicitTier := rapid.OneOf(rapid.SampledFrom(statePool), rapid.String()).Draw(t, "explicit_tier")
		legacyMode := rapid.OneOf(rapid.SampledFrom(statePool), rapid.String()).Draw(t, "legacy_mode")
		legacyPolicy := rapid.OneOf(rapid.SampledFrom(statePool), rapid.String()).Draw(t, "legacy_policy")
		reversible := drawOpt(t, "reversible")
		parkWatch := drawOpt(t, "park_watch")

		state := ResolveGlobalPermissionState(explicitTier, legacyMode, legacyPolicy, reversible, parkWatch)
		if !state.EffectiveTier.Valid() {
			t.Fatalf("non-canonical effective tier %q for %q/%q/%q", state.EffectiveTier, explicitTier, legacyMode, legacyPolicy)
		}
		if !state.AssistantPolicy.Valid() {
			t.Fatalf("non-canonical assistant policy %q", state.AssistantPolicy)
		}
		if !state.LegacyAgentMode.Valid() {
			t.Fatalf("non-canonical legacy agent mode %q", state.LegacyAgentMode)
		}
		parsedExplicit, explicitOK := ParsePermissionTier(explicitTier)
		if state.PermissionTierExplicit != explicitOK {
			t.Fatalf("explicit=%v for stored %q, want %v", state.PermissionTierExplicit, explicitTier, explicitOK)
		}
		if explicitOK && string(state.EffectiveTier) != parsedExplicit {
			t.Fatalf("explicit tier %q did not win: %+v", explicitTier, state)
		}
		// Never silently escalate legacy full-access mode with guided or empty orchestration and no explicit tier.
		trimmedExplicit := strings.TrimSpace(explicitTier)
		if !explicitOK && trimmedExplicit == "" && state.LegacyAgentMode == assistantwire.LegacyAgentModeBypassPermissions &&
			!equalFoldTrim(legacyPolicy, "autonomous") {
			if state.EffectiveTier != assistantwire.PermissionTierDefault || state.AssistantPolicy != assistantwire.AssistantPolicyGuided ||
				!state.LegacyMixed || !state.ReconciliationRequired || state.LegacyAgentMode != assistantwire.LegacyAgentModeBypassPermissions {
				t.Fatalf("legacy mixed state not fail-closed: %+v", state)
			}
		}
		// A stored explicit tier that is not one of the four canonical tiers is not mixed legacy state, but it still
		// needs reconciliation and never escalates to full access.
		if !explicitOK && trimmedExplicit != "" && !state.ReconciliationRequired {
			t.Fatalf("invalid explicit tier did not require reconciliation: %+v", state)
		}
		// Full access and autonomous policy always agree.
		if (state.EffectiveTier == assistantwire.PermissionTierFullAccess) != (state.AssistantPolicy == assistantwire.AssistantPolicyAutonomous) {
			t.Fatalf("effective tier/policy split: %+v", state)
		}
		// A synced explicit tier never requires reconciliation; any mixed state always does.
		if state.LegacyMixed && !state.ReconciliationRequired {
			t.Fatalf("mixed state did not require reconciliation: %+v", state)
		}
		if explicitOK && state.EffectiveTier == assistantwire.PermissionTier(parsedExplicit) &&
			legacyMode == DeriveGlobalEffects(parsedExplicit).DefaultPermissionMode() &&
			equalFoldTrim(legacyPolicy, DeriveGlobalEffects(parsedExplicit).OrchestrationPolicy()) &&
			reversible != nil && *reversible == DeriveGlobalEffects(parsedExplicit).AutoApproveReversibleSettings() &&
			parkWatch != nil && *parkWatch == DeriveGlobalEffects(parsedExplicit).ParkWatchAutoApprove() {
			if state.ReconciliationRequired || state.LegacyMixed {
				t.Fatalf("synced explicit state flagged: %+v", state)
			}
		}
	})
}

func equalFoldTrim(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
