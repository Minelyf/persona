package turnerr_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/modelretry"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/turnerr"
)

func TestExplicitAccountRestrictionsWrappedIn429Or503(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{
			name: "429_account_suspended",
			text: `API Error: 429 {"error":{"type":"account_suspended"}}`,
		},
		{
			name: "503_account_disabled",
			text: `API Error: 503 {"error":{"code":"account_disabled"}}`,
		},
		{
			name: "429_anthropic_nested_account_suspended",
			text: `API Error: 429 {"type":"error","error":{"type":"account_suspended","message":"This account has been suspended."}}`,
		},
		{
			name: "503_google_details_consumer_suspended",
			text: `API Error: 503 {"error":{"code":503,"status":"UNAVAILABLE","details":[{"reason":"CONSUMER_SUSPENDED"}]}}`,
		},
		{
			name: "429_hyphenated_account_disabled_with_request_id",
			text: `API Error: 429 {"error":{"code":"ACCOUNT-DISABLED"}} · Request id: req_12345678`,
		},
		{
			name: "cli_resource_exhausted_429_account_suspended",
			text: `⚠ RESOURCE_EXHAUSTED (code 429): {"error":{"type":"account_suspended"}}`,
		},
		{
			name: "cli_unavailable_503_account_disabled",
			text: `⚠ UNAVAILABLE (code 503): {"error":{"code":"account_disabled"}}`,
		},
		{
			name: "api_error_cli_resource_exhausted_429_account_suspended",
			text: `API Error: ⚠ RESOURCE_EXHAUSTED (code 429): {"error":{"type":"account_suspended"}}`,
		},
		{
			name: "api_error_cli_unavailable_503_account_disabled",
			text: `API Error: ⚠ UNAVAILABLE (code 503): {"error":{"code":"account_disabled"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, stale := range []struct {
				label string
				sess  proto.Session
			}{
				{
					label: "stale_transient_kind",
					sess:  proto.Session{TurnError: tc.text, TurnErrorKind: proto.TurnErrorTransient},
				},
				{
					label: "stale_rate_limited_code",
					sess:  proto.Session{TurnError: tc.text, TurnErrorKind: proto.TurnErrorTransient, TurnErrorCode: proto.TurnErrorRateLimited},
				},
				{
					label: "stale_upstream_unavailable_code",
					sess:  proto.Session{TurnError: tc.text, TurnErrorKind: proto.TurnErrorTransient, TurnErrorCode: proto.TurnErrorUpstreamUnavailable},
				},
				{
					label: "stale_capacity_unavailable_code",
					sess:  proto.Session{TurnError: tc.text, TurnErrorKind: proto.TurnErrorTransient, TurnErrorCode: proto.TurnErrorCapacityUnavailable},
				},
			} {
				t.Run(stale.label, func(t *testing.T) {
					if got := turnerr.TurnErrorCode(tc.text); got != proto.TurnErrorAccountRestricted {
						t.Errorf("TurnErrorCode(%q) = %q, want %q", tc.text, got, proto.TurnErrorAccountRestricted)
					}
					if got := turnerr.SessionTurnErrorCode(stale.sess); got != proto.TurnErrorAccountRestricted {
						t.Errorf("SessionTurnErrorCode = %q, want %q", got, proto.TurnErrorAccountRestricted)
					}
					if !turnerr.UserTurnError(proto.TurnErrorAccountRestricted) {
						t.Errorf("UserTurnError(%q) = false, want true", proto.TurnErrorAccountRestricted)
					}
					if turnerr.TurnErrorTransient(stale.sess) {
						t.Errorf("TurnErrorTransient = true, want false")
					}
					if turnerr.TransientError(tc.text) {
						t.Errorf("TransientError = true, want false")
					}
					if !turnerr.PermanentUserError(tc.text) {
						t.Errorf("PermanentUserError = false, want true")
					}
					if turnerr.TransientRateLimited(stale.sess) {
						t.Errorf("TransientRateLimited = true, want false")
					}
					if got, ok := turnerr.GatewayOrUpstreamTurnFailure(stale.sess); ok {
						t.Errorf("GatewayOrUpstreamTurnFailure = (%q, true), want (_, false)", got)
					}
					if got := turnerr.ClassifySessionUpstreamError(stale.sess); got != turnerr.UpstreamNone {
						t.Errorf("ClassifySessionUpstreamError = %q, want %q", got, turnerr.UpstreamNone)
					}
					if turnerr.LauncherTurnFailed(stale.sess) {
						t.Errorf("LauncherTurnFailed = true, want false")
					}
					if modelretry.Temporary(tc.text) {
						t.Errorf("modelretry.Temporary = true, want false")
					}
					if !modelretry.Permanent(tc.text) {
						t.Errorf("modelretry.Permanent = false, want true")
					}
				})
			}
		})
	}
}

func TestAccountRestrictionBoundariesAndNonRegressions(t *testing.T) {
	t.Run("ordinary_429_remains_recoverable", func(t *testing.T) {
		for _, text := range []string{
			"API Error: 429 Too Many Requests",
			`API Error: 429 {"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"Too many requests"}}`,
			`API Error: 429 {"error":{"type":"rate_limit_error","message":"see docs for account_suspended"}}`,
		} {
			s := proto.Session{TurnError: text, TurnErrorKind: proto.TurnErrorTransient}
			if got := turnerr.SessionTurnErrorCode(s); got != proto.TurnErrorRateLimited {
				t.Errorf("SessionTurnErrorCode(%q) = %q, want %q", text, got, proto.TurnErrorRateLimited)
			}
			if !turnerr.TurnErrorTransient(s) {
				t.Errorf("TurnErrorTransient(%q) = false, want true", text)
			}
			if !turnerr.TransientRateLimited(s) {
				t.Errorf("TransientRateLimited(%q) = false, want true", text)
			}
			if modelretry.AccountRestricted(text) {
				t.Errorf("AccountRestricted(%q) = true, want false", text)
			}
		}
	})

	t.Run("ordinary_503_and_capacity_remain_recoverable", func(t *testing.T) {
		for _, text := range []string{
			"API Error: 503 temporarily unavailable",
			"API Error: 503 Service Unavailable",
			`API Error: 503 {"error":{"type":"service_unavailable","code":"account_concurrency_full"}}`,
		} {
			s := proto.Session{TurnError: text, TurnErrorKind: proto.TurnErrorTransient}
			if got := turnerr.SessionTurnErrorCode(s); got == proto.TurnErrorAccountRestricted {
				t.Errorf("SessionTurnErrorCode(%q) = %q, must not be account_restricted", text, got)
			}
			if !turnerr.TurnErrorTransient(s) {
				t.Errorf("TurnErrorTransient(%q) = false, want true", text)
			}
			if _, ok := turnerr.GatewayOrUpstreamTurnFailure(s); !ok {
				t.Errorf("GatewayOrUpstreamTurnFailure(%q) = false, want true", text)
			}
		}

		noAcct := proto.Session{
			TurnError:     `API Error: 503 {"error":{"code":"no_account","message":"no eligible upstream account"}}`,
			TurnErrorKind: proto.TurnErrorTransient,
		}
		if got := turnerr.SessionTurnErrorCode(noAcct); got != proto.TurnErrorUpstreamUnavailable {
			t.Errorf("no_account SessionTurnErrorCode = %q, want %q", got, proto.TurnErrorUpstreamUnavailable)
		}
		if !turnerr.TurnErrorTransient(noAcct) {
			t.Errorf("no_account TurnErrorTransient = false, want true")
		}
	})

	t.Run("auth_expiry_and_refusal_stay_distinct", func(t *testing.T) {
		auth := proto.Session{TurnError: "API Error: 401 Invalid API key", TurnErrorKind: proto.TurnErrorUser}
		if got := turnerr.SessionTurnErrorCode(auth); got != proto.TurnErrorAuthFailed {
			t.Errorf("auth SessionTurnErrorCode = %q, want %q", got, proto.TurnErrorAuthFailed)
		}
		oauth := proto.Session{TurnError: "OAuth token has expired", TurnErrorKind: proto.TurnErrorUser}
		if got := turnerr.SessionTurnErrorCode(oauth); got != proto.TurnErrorAuthFailed {
			t.Errorf("oauth SessionTurnErrorCode = %q, want %q", got, proto.TurnErrorAuthFailed)
		}
		refusal := proto.Session{
			TurnError:     "API Error: 400 Request blocked due to prohibited content guidelines. Please modify your input and retry.",
			TurnErrorKind: proto.TurnErrorUser,
		}
		if got := turnerr.SessionTurnErrorCode(refusal); got == proto.TurnErrorAccountRestricted {
			t.Errorf("refusal SessionTurnErrorCode = %q, must not be account_restricted", got)
		}
	})

	t.Run("ordinary_prose_and_tool_output_never_match", func(t *testing.T) {
		for _, text := range []string{
			"The test verified account_suspended and account_disabled handling.",
			`I inspected the log line: API Error: 429 {"error":{"type":"account_suspended"}}`,
			`grep: fixtures/err.json:1: {"error":{"code":"account_disabled"}}`,
			`Status report: {"status":"ok","code":"account_disabled"}`,
			`Error handling: {"code":"account_disabled"}`,
			`Error: I ran grep {"error":{"code":"account_disabled"}}`,
			`INFO: {"status":"ok","code":"account_disabled"}`,
			`⚠ Careful: {"error":{"code":"account_disabled"}}`,
			`{"status":"ok","code":"account_disabled"}`,
			`{"note":"account_suspended"}`,
		} {
			if modelretry.AccountRestricted(text) {
				t.Errorf("AccountRestricted(%q) = true, want false", text)
			}
			if got := turnerr.TurnErrorCode(text); got == proto.TurnErrorAccountRestricted {
				t.Errorf("TurnErrorCode(%q) = %q, must not be account_restricted", text, got)
			}
		}
	})
}
