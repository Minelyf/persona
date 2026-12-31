package permissionmodel_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/nwverse/persona/server/internal/permissionmodel"
)

func browserRegistry(t failer) *permissionmodel.CapabilityRegistry {
	registry, err := permissionmodel.NewCapabilityRegistry()
	if err != nil {
		t.Fatalf("NewCapabilityRegistry: %v", err)
	}
	if err := permissionmodel.RegisterAgentBrowserCapabilities(registry); err != nil {
		t.Fatalf("RegisterAgentBrowserCapabilities: %v", err)
	}
	return registry
}

func TestRapidOriginCanonicalRoundTripAndWildcardBoundary(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		scheme := rapid.SampledFrom([]string{"http", "https"}).Draw(t, "scheme")
		otherScheme := "https"
		if scheme == "https" {
			otherScheme = "http"
		}
		host := rapid.StringMatching(`[a-z][a-z0-9-]{0,10}[a-z0-9]`).Draw(t, "host") +
			"." + rapid.SampledFrom([]string{"example.com", "example.org", "test.example.com"}).Draw(t, "base")
		port := rapid.SampledFrom([]int{0, 80, 443, 8080, 8443, 65535}).Draw(t, "port")
		otherPort := rapid.SampledFrom([]int{8080, 8443, 9443, 65535}).Draw(t, "other_port")
		defaultPort := 443
		if scheme == "http" {
			defaultPort = 80
		}
		effectivePort := ""
		if port != 0 && port != defaultPort {
			effectivePort = strconv.Itoa(port)
		}
		canonical := scheme + "://" + host
		if effectivePort != "" {
			canonical += ":" + effectivePort
		}
		raw := strings.ToUpper(scheme) + "://" + strings.ToUpper(host) + "/"
		if port != 0 {
			raw = strings.ToUpper(scheme) + "://" + strings.ToUpper(host) + ":" + strconv.Itoa(port) + "/"
		}
		got, err := permissionmodel.ParseOrigin(raw)
		if err != nil {
			t.Fatalf("ParseOrigin(%q) error: %v", raw, err)
		}
		if got != canonical {
			t.Fatalf("ParseOrigin(%q) = %q, want %q", raw, got, canonical)
		}
		again, err := permissionmodel.ParseOrigin(got)
		if err != nil || again != got {
			t.Fatalf("ParseOrigin(%q) not idempotent: %q, %v", got, again, err)
		}
		if !permissionmodel.OriginMatches(got, got) {
			t.Fatalf("canonical origin %q does not match itself", got)
		}
		if canonicalAllowed, ok := permissionmodel.BrowserOriginAllowed(got, []string{got}); !ok || canonicalAllowed != got {
			t.Fatalf("BrowserOriginAllowed(%q, [%q]) = %q, %v", got, got, canonicalAllowed, ok)
		}

		pattern := scheme + "://*." + host
		if effectivePort != "" {
			pattern += ":" + effectivePort
		}
		if _, err := permissionmodel.ParseOriginPattern(pattern); err != nil {
			t.Fatalf("ParseOriginPattern(%q): %v", pattern, err)
		}
		sub := rapid.StringMatching(`[a-z][a-z0-9-]{0,8}[a-z0-9]`).Draw(t, "sub")
		subOrigin := scheme + "://" + sub + "." + host
		if effectivePort != "" {
			subOrigin += ":" + effectivePort
		}
		if !permissionmodel.OriginMatches(subOrigin, pattern) {
			t.Fatalf("subdomain origin %q did not match %q", subOrigin, pattern)
		}
		if permissionmodel.OriginMatches(canonical, pattern) {
			t.Fatalf("apex origin %q matched wildcard %q", canonical, pattern)
		}
		lookalikes := []string{
			scheme + "://" + host + ".evil.com",
			scheme + "://evil-" + host,
			scheme + "://" + sub + "." + host + ".evil.com",
		}
		for _, lookalike := range lookalikes {
			if effectivePort != "" {
				lookalike += ":" + effectivePort
			}
			if permissionmodel.OriginMatches(lookalike, pattern) {
				t.Fatalf("lookalike origin %q matched wildcard %q", lookalike, pattern)
			}
		}
		if otherPort != port {
			mismatch := scheme + "://" + sub + "." + host + ":" + strconv.Itoa(otherPort)
			if permissionmodel.OriginMatches(mismatch, pattern) {
				t.Fatalf("port mismatch origin %q matched wildcard %q", mismatch, pattern)
			}
		}
		crossScheme := otherScheme + "://" + sub + "." + host
		if effectivePort != "" {
			crossScheme += ":" + effectivePort
		}
		if permissionmodel.OriginMatches(crossScheme, pattern) {
			t.Fatalf("cross-scheme origin %q matched wildcard %q", crossScheme, pattern)
		}
	})
}

func TestRapidOriginAttackVectorsRejected(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		scheme := rapid.SampledFrom([]string{"http", "https"}).Draw(t, "scheme")
		otherScheme := "https"
		if scheme == "https" {
			otherScheme = "http"
		}
		host := rapid.StringMatching(`[a-z][a-z0-9-]{0,10}[a-z0-9]`).Draw(t, "host") +
			"." + rapid.SampledFrom([]string{"example.com", "example.org"}).Draw(t, "base")
		origin, err := permissionmodel.ParseOrigin(scheme + "://" + host)
		if err != nil {
			t.Fatalf("ParseOrigin(%q): %v", scheme+"://"+host, err)
		}
		type attack struct {
			raw     string
			invalid bool
		}
		attacks := []attack{
			{scheme + "://" + host + ".evil.example", false},
			{scheme + "://evil-" + host, false},
			{scheme + "://" + host + "@evil.example", true},
			{scheme + "://" + host + "\\@evil.example", true},
			{otherScheme + "://" + host, false},
			{scheme + "://" + host + ":8443", false},
			{scheme + "://" + host + "/path", true},
			{scheme + "://" + host + "?token=1", true},
			{scheme + "://" + host + "#fragment", true},
			{"javascript:alert(1)", true},
			{"file:///etc/passwd", true},
			{"data:text/html,<script>", true},
			{"chrome://settings", true},
		}
		if strings.HasSuffix(host, ".example.com") {
			attacks = append(attacks, attack{scheme + "://" + host + ".example.com", false})
		}
		for _, tc := range attacks {
			if permissionmodel.OriginMatches(tc.raw, origin) {
				t.Fatalf("attack origin %q matched %q", tc.raw, origin)
			}
			if permissionmodel.OriginAllowed(tc.raw, []string{origin}) {
				t.Fatalf("attack origin %q allowed by %q", tc.raw, origin)
			}
			_, err := permissionmodel.ParseOrigin(tc.raw)
			if tc.invalid && err == nil {
				t.Fatalf("ParseOrigin accepted attack %q", tc.raw)
			}
		}
	})
}

func TestRapidOriginArbitraryStringsFailClosed(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.String().Draw(t, "raw")
		canonical, err := permissionmodel.ParseOrigin(raw)
		if err != nil {
			if _, ok := permissionmodel.BrowserOriginAllowed(raw, []string{"*"}); ok {
				t.Fatalf("invalid origin %q allowed by *", raw)
			}
			return
		}
		if canonical != strings.ToLower(canonical) || strings.ContainsAny(canonical, "\\@%?# \t\n\r") {
			t.Fatalf("ParseOrigin(%q) = %q, unsafe canonical form", raw, canonical)
		}
		again, err := permissionmodel.ParseOrigin(canonical)
		if err != nil || again != canonical {
			t.Fatalf("canonical %q not idempotent: %q, %v", canonical, again, err)
		}
		if !permissionmodel.OriginMatches(canonical, canonical) {
			t.Fatalf("canonical %q does not match itself", canonical)
		}
		if _, ok := permissionmodel.BrowserOriginAllowed(canonical, []string{"*"}); ok {
			t.Fatalf("origin %q allowed by wildcard-all pattern", canonical)
		}
	})
}

func TestRapidAgentBrowserEvaluationInvariants(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		registry := browserRegistry(t)
		preset := rapid.SampledFrom(permissionmodel.PresetNames()).Draw(t, "preset")
		action := rapid.SampledFrom(permissionmodel.AgentBrowserActionNames()).Draw(t, "action")
		trigger := rapid.SampledFrom(allTriggers).Draw(t, "trigger")
		inherited := rapid.SampledFrom([]permissionmodel.Outcome{
			"", permissionmodel.OutcomeAllow, permissionmodel.OutcomeAllowAudit,
			permissionmodel.OutcomeConfirm, permissionmodel.OutcomeIsolate, permissionmodel.OutcomeDeny,
			"bogus",
		}).Draw(t, "inherited")
		policy, ok := permissionmodel.Preset(preset)
		if !ok {
			t.Fatalf("Preset(%q) not found", preset)
		}
		policy.Trigger.AutomationRules = []permissionmodel.AutomationRuleSpec{{
			ID:              "browser-rapid",
			Source:          "*",
			AllowedActions:  permissionmodel.AgentBrowserActionNames(),
			TargetAllowlist: []string{"*"},
		}}
		baseReq := permissionmodel.EvalRequest{
			Trigger: permissionmodel.TriggerContext{Source: trigger},
			Action:  action,
			Target:  "https://app.example.com",
		}
		base := permissionmodel.Evaluate(baseReq, policy, registry)
		req := baseReq
		req.InheritedCeiling = inherited
		res := permissionmodel.Evaluate(req, policy, registry)
		if res.EffectiveCeiling != res.Outcome {
			t.Fatalf("effective ceiling %q != outcome %q", res.EffectiveCeiling, res.Outcome)
		}
		if testRank(res.Outcome) < testRank(base.Outcome) {
			t.Fatalf("inherited ceiling amplified outcome: %q -> %q", base.Outcome, res.Outcome)
		}
		switch inherited {
		case "":
			if !reflect.DeepEqual(res, base) {
				t.Fatalf("empty inherited changed result: %+v vs %+v", res, base)
			}
		case "bogus":
			if res.Outcome != permissionmodel.OutcomeDeny || !res.RequiresAudit {
				t.Fatalf("invalid inherited result = %+v, want audited deny", res)
			}
			if testRank(base.Outcome) < testRank(permissionmodel.OutcomeDeny) {
				if res.ReasonCode != permissionmodel.ReasonDenyInheritedCeiling {
					t.Fatalf("invalid inherited reason = %q, want deny_inherited_ceiling", res.ReasonCode)
				}
			} else if res.ReasonCode != base.ReasonCode {
				t.Fatalf("invalid inherited changed already-denied reason %q -> %q", base.ReasonCode, res.ReasonCode)
			}
		default:
			if testRank(res.Outcome) < testRank(inherited) {
				t.Fatalf("inherited %q weakened to %q", inherited, res.Outcome)
			}
		}
		if action == permissionmodel.AgentBrowserActionPolicyChange && trigger != permissionmodel.TriggerOwnerDirect {
			if res.Outcome != permissionmodel.OutcomeDeny || res.ReasonCode != permissionmodel.ReasonDenyPolicyMutationTrigger ||
				!res.RequiresAudit {
				t.Fatalf("non-owner policy_change = %+v, want audited deny", res)
			}
		}

		agentRes := permissionmodel.EvaluateAgentBrowser(req, policy, registry)
		if action == permissionmodel.AgentBrowserActionCookieAccess || action == permissionmodel.AgentBrowserActionPolicyChange {
			if agentRes.Outcome != permissionmodel.OutcomeDeny || agentRes.ReasonCode != permissionmodel.ReasonDenyAgentBrowserBlocked ||
				agentRes.StrictestTrack != permissionmodel.TrackCredentialsSovereignty || !agentRes.RequiresAudit {
				t.Fatalf("blocked action %q = %+v, want audited deny", action, agentRes)
			}
		} else if !reflect.DeepEqual(agentRes, res) {
			t.Fatalf("EvaluateAgentBrowser(%q) = %+v, want Evaluate %+v", action, agentRes, res)
		}
	})
}
