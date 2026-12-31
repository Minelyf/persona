package permissionmodel_test

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/browsersite"
	"github.com/nwverse/persona/server/internal/permissionmodel"
)

func TestParseOriginCanonicalizes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"https://app.example.com", "https://app.example.com"},
		{"HTTPS://APP.Example.COM", "https://app.example.com"},
		{"HTTPS://App.Example.COM:443/", "https://app.example.com"},
		{"https://app.example.com/", "https://app.example.com"},
		{"http://app.example.com", "http://app.example.com"},
		{"HTTP://App.Example.COM:80/", "http://app.example.com"},
		{"http://app.example.com:8080", "http://app.example.com:8080"},
		{"https://app.example.com:8443", "https://app.example.com:8443"},
		{"https://app.example.com:80", "https://app.example.com:80"},
		{"http://app.example.com:443", "http://app.example.com:443"},
		{"http://localhost:3000", "http://localhost:3000"},
		{"https://127.0.0.1:8443", "https://127.0.0.1:8443"},
		{"https://[::1]", "https://[::1]"},
		{"http://[::1]:8080", "http://[::1]:8080"},
		{"https://[2001:0DB8::1]:443", "https://[2001:db8::1]"},
		{"https://[::ffff:192.0.2.1]", "https://192.0.2.1"},
		{"https://xn--bcher-kva.example", "https://xn--bcher-kva.example"},
	}
	for _, tc := range cases {
		got, err := permissionmodel.ParseOrigin(tc.raw)
		if err != nil {
			t.Errorf("ParseOrigin(%q) error = %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseOrigin(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		again, err := permissionmodel.ParseOrigin(got)
		if err != nil || again != got {
			t.Errorf("ParseOrigin(%q) not idempotent: %q, %v", got, again, err)
		}
	}
}

func TestParseOriginRejectsUnsafeInputs(t *testing.T) {
	t.Parallel()
	inputs := []string{
		"",
		" https://app.example.com",
		"https://app.example.com ",
		"https://app.example.com\t",
		"https://app.example.com\n",
		"https://app.example.com\r",
		"https://app.example.com\x00",
		"https://app.example.com\x7f",
		"https://app example.com",
		"https://app.example.com\u00a0",
		"https://app.example.com\\@evil.com",
		"https:\\\\app.example.com",
		"https://app.example.com\\evil.com",
		"https://user:pass@app.example.com",
		"https://app.example.com@evil.com",
		"https://app.example.com:443@evil.com",
		"https://@app.example.com",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html,hi",
		"chrome://settings",
		"ws://app.example.com",
		"ftp://app.example.com",
		"about:blank",
		"blob:https://app.example.com/id",
		"view-source:https://app.example.com",
		"app.example.com",
		"//app.example.com",
		"https://",
		"https:///path",
		"https:app.example.com",
		"http:example.com",
		"https://app.example.com/path",
		"https://app.example.com//",
		"https://app.example.com/?x=1",
		"https://app.example.com?x=1",
		"https://app.example.com#frag",
		"https://app.example.com/%2f",
		"https://app.example.com.",
		"https://app..example.com",
		"https://.example.com",
		"https://-app.example.com",
		"https://app-.example.com",
		"https://app_server.example.com",
		"https://*.example.com",
		"https://app.*.example.com",
		"https://example.com*",
		"https://app.example.com%2e",
		"https://app.example.com%40evil.com",
		"https://[example.com]",
		"https://[127.0.0.1]",
		"https://::1",
		"https://[::1",
		"https://[::1]extra",
		"http://2001:db8::1",
		"https://[fe80::1%25eth0]",
		"https://[::1:443",
		"https://::1]:443",
		"https://::1:443",
		"https://::1:8443",
		"https://2001:db8::1:443",
		"https://2001:db8::1:8443",
		"https://::ffff:192.0.2.1:443",
		"https://app.example.com:0",
		"https://app.example.com:65536",
		"https://app.example.com:99999",
		"https://app.example.com:-1",
		"https://app.example.com:+443",
		"https://app.example.com:abc",
		"https://app.example.com:",
		"https://app.example.com:/",
		"https://app.example.com:0443",
		"https://app.example.com:80:80",
		"https://[::1].",
		"https://[::1]x",
		"https://[::1]:443:80",
		"https://[::1]:",
		"https://[]",
		"https://[v1.fe80::]",
		"https://app.example.com://evil.com",
		"https://https://app.example.com",
		"https://app.example.com:443/evil",
		"https://example.com:01",
		"https://example.com:999999999999999999999",
		"https://\u4f8b\u3048.example",
	}
	for _, raw := range inputs {
		if got, err := permissionmodel.ParseOrigin(raw); err == nil {
			t.Errorf("ParseOrigin(%q) = %q, want error", raw, got)
		}
	}
}

func TestUnbracketedIPv6TailPortOriginsFailClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw     string
		pattern string
	}{
		{"https://::1:443", "https://[::1]"},
		{"https://::1:8443", "https://[::1]:8443"},
		{"https://2001:db8::1:443", "https://[2001:db8::1]"},
		{"https://2001:db8::1:8443", "https://[2001:db8::1]:8443"},
		{"https://::ffff:192.0.2.1:443", "https://192.0.2.1"},
		{"https://[::1:443", "https://[::1]"},
		{"https://::1]:443", "https://[::1]:443"},
	}
	for _, tc := range cases {
		if got, err := permissionmodel.ParseOrigin(tc.raw); err == nil {
			t.Errorf("ParseOrigin(%q) = %q, want error", tc.raw, got)
		}
		if permissionmodel.OriginMatches(tc.raw, tc.pattern) {
			t.Errorf("OriginMatches(%q, %q) = true, want false", tc.raw, tc.pattern)
		}
		if permissionmodel.OriginAllowed(tc.raw, []string{tc.pattern}) {
			t.Errorf("OriginAllowed(%q, [%q]) = true, want false", tc.raw, tc.pattern)
		}
		if canonical, ok := permissionmodel.BrowserOriginAllowed(tc.raw, []string{tc.pattern}); ok || canonical != "" {
			t.Errorf("BrowserOriginAllowed(%q, [%q]) = %q, %v; want fail closed", tc.raw, tc.pattern, canonical, ok)
		}
		if got, err := permissionmodel.ParseOriginPattern(tc.raw); err == nil {
			t.Errorf("ParseOriginPattern(%q) = %q, want error", tc.raw, got)
		}
	}
	for _, pattern := range []string{
		"https://*.::1:443",
		"https://*.2001:db8::1:443",
		"https://*::ffff:192.0.2.1:443",
	} {
		if got, err := permissionmodel.ParseOriginPattern(pattern); err == nil {
			t.Errorf("ParseOriginPattern(%q) = %q, want error", pattern, got)
		}
		if permissionmodel.OriginMatches("https://app.example.com", pattern) {
			t.Errorf("OriginMatches(%q, %q) = true, want false", "https://app.example.com", pattern)
		}
	}
}

func TestParseOriginAlignsWithBrowsersiteForHTTPS(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"https://app.example.com",
		"HTTPS://App.Example.COM:443/",
		"https://app.example.com:8443",
		"https://app.example.com:80",
		"https://127.0.0.1:8443",
		"https://[::1]",
		"https://[2001:0DB8::1]:443",
		"https://[::1]:8443",
		"https://app.example.com/",
	} {
		siteOrigin, siteErr := browsersite.ParseOrigin(raw)
		modelOrigin, modelErr := permissionmodel.ParseOrigin(raw)
		if siteErr != nil || modelErr != nil {
			t.Errorf("%q: browsersite=%v model=%v, want both ok", raw, siteErr, modelErr)
			continue
		}
		if siteOrigin != modelOrigin {
			t.Errorf("%q: browsersite %q != permissionmodel %q", raw, siteOrigin, modelOrigin)
		}
	}
}

func TestParseOriginPatternAndMatches(t *testing.T) {
	t.Parallel()
	validPatterns := []struct {
		pattern string
		want    string
	}{
		{"https://app.example.com", "https://app.example.com"},
		{"HTTPS://App.Example.COM:443", "https://app.example.com"},
		{"https://*.example.com", "https://*.example.com"},
		{"HTTPS://*.Example.COM:443/", "https://*.example.com"},
		{"http://*.example.com", "http://*.example.com"},
		{"http://*.example.com:80", "http://*.example.com"},
		{"https://*.example.com:8443", "https://*.example.com:8443"},
		{"http://localhost:3000", "http://localhost:3000"},
	}
	for _, tc := range validPatterns {
		got, err := permissionmodel.ParseOriginPattern(tc.pattern)
		if err != nil || got != tc.want {
			t.Errorf("ParseOriginPattern(%q) = %q, %v; want %q", tc.pattern, got, err, tc.want)
		}
	}
	invalidPatterns := []string{
		"",
		"*",
		"*.example.com",
		"https://*",
		"https://example.com*",
		"https://*.*.example.com",
		"https://example.*.com",
		"https://**.example.com",
		"https://*.example.com/path",
		"https://*.example.com//",
		"https://*.example.com:",
		"https://*.example.com:0",
		"https://*.example.com:65536",
		"https://*.example.com:0443",
		"https://*.127.0.0.1",
		"https://*.com",
		"https://*.co.uk",
		"https://*.localhost",
		"https://*.example.com@evil.com",
		"https://*.example.com\\evil.com",
		"javascript://*.example.com",
		"https://*.example.com?x",
		"https://*.example.com#f",
		"https://*.example.com.",
		"https://*.-example.com",
	}
	for _, pattern := range invalidPatterns {
		if got, err := permissionmodel.ParseOriginPattern(pattern); err == nil {
			t.Errorf("ParseOriginPattern(%q) = %q, want error", pattern, got)
		}
	}

	type matchCase struct {
		origin string
		want   bool
	}
	matches := []struct {
		pattern string
		cases   []matchCase
	}{
		{"https://app.example.com", []matchCase{
			{"https://app.example.com", true},
			{"HTTPS://APP.EXAMPLE.COM:443/", true},
			{"https://app.example.com/", true},
			{"https://sub.app.example.com", false},
			{"https://app.example.com.evil.com", false},
			{"https://evil-app.example.com", false},
			{"https://app.example.com:8443", false},
			{"http://app.example.com", false},
			{"https://app.example.com@evil.com", false},
			{"https://app.example.com\\@evil.com", false},
		}},
		{"https://*.example.com", []matchCase{
			{"https://sub.example.com", true},
			{"https://a.b.example.com", true},
			{"HTTPS://Sub.Example.COM:443/", true},
			{"https://example.com", false},
			{"https://example.com.evil.com", false},
			{"https://evil-example.com", false},
			{"https://sub.example.com.evil.com", false},
			{"https://sub.example.com:8443", false},
			{"http://sub.example.com", false},
			{"https://sub.example.com@evil.com", false},
			{"https://sub.example.com\\@evil.com", false},
			{"https://127.0.0.1", false},
		}},
		{"https://*.example.com:8443", []matchCase{
			{"https://sub.example.com:8443", true},
			{"https://sub.example.com", false},
			{"https://sub.example.com:443", false},
			{"http://sub.example.com:8443", false},
		}},
		{"http://*.example.com:8080", []matchCase{
			{"http://sub.example.com:8080", true},
			{"https://sub.example.com:8080", false},
			{"http://sub.example.com:80", false},
			{"http://sub.example.com", false},
		}},
		{"http://localhost:3000", []matchCase{
			{"http://localhost:3000", true},
			{"http://localhost", false},
			{"https://localhost:3000", false},
		}},
		{"http://127.0.0.1:8080", []matchCase{
			{"http://127.0.0.1:8080", true},
			{"http://127.0.0.1", false},
			{"http://localhost:8080", false},
		}},
		{"https://[::1]:8443", []matchCase{
			{"https://[0:0:0:0:0:0:0:1]:8443", true},
			{"https://[::1]", false},
		}},
	}
	for _, group := range matches {
		for _, tc := range group.cases {
			if got := permissionmodel.OriginMatches(tc.origin, group.pattern); got != tc.want {
				t.Errorf("OriginMatches(%q, %q) = %v, want %v", tc.origin, group.pattern, got, tc.want)
			}
		}
	}
}

func TestOriginAllowedPolicyAllowlist(t *testing.T) {
	t.Parallel()
	scope := permissionmodel.ScopeLimits{AllowedChannels: []string{
		"https://*.example.com",
		"https://app.example.org:8443",
		"http://localhost:3000",
	}}
	valid := []struct {
		raw       string
		canonical string
		want      bool
	}{
		{"HTTPS://Dashboard.Example.COM/", "https://dashboard.example.com", true},
		{"https://app.example.org:8443", "https://app.example.org:8443", true},
		{"http://localhost:3000", "http://localhost:3000", true},
		{"https://app.example.com.evil.com", "", false},
		{"https://evil-example.com", "", false},
		{"https://app.example.com@evil.com", "", false},
		{"https://app.example.com\\@evil.com", "", false},
		{"http://dashboard.example.com", "", false},
		{"https://app.example.org", "", false},
		{"https://app.example.org:8443.evil.com", "", false},
	}
	for _, tc := range valid {
		canonical, ok := permissionmodel.BrowserOriginAllowed(tc.raw, scope.AllowedChannels)
		if ok != tc.want || canonical != tc.canonical {
			t.Errorf("BrowserOriginAllowed(%q) = %q, %v; want %q, %v", tc.raw, canonical, ok, tc.canonical, tc.want)
		}
		if got := permissionmodel.OriginAllowed(tc.raw, scope.AllowedChannels); got != tc.want {
			t.Errorf("OriginAllowed(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	failClosed := []struct {
		raw     string
		allowed []string
	}{
		{"https://app.example.com", nil},
		{"https://app.example.com", []string{}},
		{"https://app.example.com", []string{"*"}},
		{"https://app.example.com", []string{"https://app.example.com*"}},
		{"https://app.example.com.evil.com", []string{"https://app.example.com*"}},
		{"https://app.example.com", []string{"https://*.com"}},
		{"https://app.example.com", []string{"https://*.co.uk"}},
		{"https://app.example.com", []string{"not-an-origin"}},
		{"not-an-origin", []string{"https://app.example.com"}},
		{"", []string{"https://app.example.com"}},
	}
	for _, tc := range failClosed {
		canonical, ok := permissionmodel.BrowserOriginAllowed(tc.raw, tc.allowed)
		if ok || canonical != "" {
			t.Errorf("BrowserOriginAllowed(%q, %q) = %q, %v; want fail closed", tc.raw, tc.allowed, canonical, ok)
		}
		if permissionmodel.OriginAllowed(tc.raw, tc.allowed) {
			t.Errorf("OriginAllowed(%q, %q) = true, want false", tc.raw, tc.allowed)
		}
	}
}

func TestOriginCanonicalOutputHasNoUnsafeCharacters(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"HTTPS://App.Example.COM:443/",
		"http://APP.example.com:8080",
		"https://[2001:0DB8::1]:8443",
		"http://localhost:3000",
	} {
		canonical, err := permissionmodel.ParseOrigin(raw)
		if err != nil {
			t.Fatalf("ParseOrigin(%q): %v", raw, err)
		}
		if canonical != strings.ToLower(canonical) {
			t.Errorf("canonical %q is not lowercase", canonical)
		}
		if strings.ContainsAny(canonical, "\\@%?# ") {
			t.Errorf("canonical %q contains an unsafe character", canonical)
		}
	}
}
