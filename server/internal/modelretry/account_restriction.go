package modelretry

import (
	"encoding/json"
	"strings"
)

var (
	accountRestrictionSubjectHints = []string{"account", "organization", "user", "consumer"}
	accountRestrictionActionHints  = []string{"suspend", "disable", "ban", "deactivat", "terminat", "restrict", "block", "lock"}
)

var accountRestrictionTokens = map[string]struct{}{
	"account_suspended":         {},
	"account_disabled":          {},
	"account_banned":            {},
	"account_deactivated":       {},
	"account_terminated":        {},
	"account_blocked":           {},
	"account_locked":            {},
	"account_restricted":        {},
	"organization_suspended":    {},
	"organization_disabled":     {},
	"user_suspended":            {},
	"user_disabled":             {},
	"billing_account_suspended": {},
	"billing_account_disabled":  {},
	"consumer_suspended":        {},
}

// AccountRestricted reports whether text carries a structured API error envelope
// whose explicit code/type/status/reason identifies a suspended, disabled, or
// otherwise restricted account. Plain conversation prose, tool output, and
// free-text error messages are ignored so non-envelope mentions never trigger.
func AccountRestricted(text string) bool {
	brace := strings.IndexByte(text, '{')
	if brace < 0 {
		return false
	}
	tail := text[brace:]
	if !containsMarker(tail, accountRestrictionSubjectHints) || !containsMarker(tail, accountRestrictionActionHints) {
		return false
	}
	prefix := strings.TrimSpace(text[:brace])
	if prefix != "" && !hasAPIErrorEnvelopePrefix(prefix) {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(tail))
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		return false
	}
	return envelopeHasAccountRestriction(root, prefix != "")
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func startsWithHTTPStatusCode(s string) bool {
	return len(s) >= 3 && (s[0] == '4' || s[0] == '5') &&
		s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9' &&
		(len(s) == 3 || !isASCIIWordByte(s[3]))
}

// hasNamedCLIStatusPrefix matches CLI streamed status errors matching proto/modelrun.go:
// "⚠ RESOURCE_EXHAUSTED (code 429):", "⚠ UNAVAILABLE (code 503):", "⚠ UNAVAILABLE:",
// or unprefixed "RESOURCE_EXHAUSTED (code 429):" / "UNAVAILABLE (code 503):".
// Uppercase STATUS (2+ chars) plus either leading warning mark or explicit "(code 4xx/5xx)"
// excludes mixed-case prose ("⚠ Careful:", "Status report:") and generic log levels ("INFO:").
func hasNamedCLIStatusPrefix(p string, hadWarning bool) bool {
	i := 0
	for i < len(p) && ((p[i] >= 'A' && p[i] <= 'Z') || p[i] == '_') {
		i++
	}
	if i < 2 || p[0] < 'A' || p[0] > 'Z' {
		return false
	}
	rest := p[i:]
	hasCode := false
	if strings.HasPrefix(rest, " (code ") {
		after := rest[len(" (code "):]
		if len(after) >= 4 && (after[0] == '4' || after[0] == '5') &&
			after[1] >= '0' && after[1] <= '9' && after[2] >= '0' && after[2] <= '9' &&
			after[3] == ')' {
			hasCode = true
			rest = after[4:]
		} else {
			return false
		}
	}
	if !hadWarning && !hasCode {
		return false
	}
	return rest == ":"
}

func hasAPIErrorEnvelopePrefix(prefix string) bool {
	if len(prefix) > 200 || strings.ContainsAny(prefix, "\r\n") {
		return false
	}
	hadWarning := strings.HasPrefix(prefix, "⚠️") || strings.HasPrefix(prefix, "⚠")
	p := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(prefix, "⚠️"), "⚠"))
	if p == "" {
		return true
	}
	// Explicit API Error / hub notice prefixes.
	if hasPrefixFold(p, "api error") {
		rest := p[len("api error"):]
		return rest == "" || rest[0] == ':' || rest[0] == ' ' || rest[0] == '\t'
	}
	if hasPrefixFold(p, "api 错误") { // i18n-ignore: hub notice prefix
		rest := p[len("api 错误"):]
		return rest == "" || strings.HasPrefix(rest, "：") || rest[0] == ':' || rest[0] == ' ' || rest[0] == '\t'
	}
	// Named CLI status prefix (e.g. "⚠ RESOURCE_EXHAUSTED (code 429):", "⚠ UNAVAILABLE (code 503):").
	if hasNamedCLIStatusPrefix(p, hadWarning) {
		return true
	}
	// Explicit HTTP / SSE / transport prefixes.
	if hasPrefixFold(p, "http ") || hasPrefixFold(p, "http/") || hasPrefixFold(p, "data:") ||
		hasPrefixFold(p, "post ") || hasPrefixFold(p, "get ") {
		return true
	}
	if hasPrefixFold(p, "unexpected status ") && startsWithHTTPStatusCode(strings.TrimSpace(p[len("unexpected status "):])) {
		return true
	}
	if hasPrefixFold(p, "request rejected") || hasPrefixFold(p, "request failed") {
		return true
	}
	// Narrow "status" prefix: require status: / status= / status code / status 4xx|5xx (excludes "Status report:").
	if hasPrefixFold(p, "status") {
		rest := p[len("status"):]
		if rest != "" && (rest[0] == ':' || rest[0] == '=') {
			return true
		}
		if len(rest) > 0 && rest[0] == ' ' {
			after := strings.TrimSpace(rest)
			if hasPrefixFold(after, "code") || startsWithHTTPStatusCode(after) {
				return true
			}
		}
		return false
	}
	// Narrow "error" prefix: require "error:" followed by empty or a valid error prefix, or "error 4xx|5xx"
	// (excludes "Error handling:" or prose sentences like "Error: I ran grep").
	if hasPrefixFold(p, "error") {
		rest := p[len("error"):]
		if strings.HasPrefix(rest, ":") {
			after := strings.TrimSpace(rest[1:])
			return after == "" || hasAPIErrorEnvelopePrefix(after)
		}
		if len(rest) > 0 && rest[0] == ' ' {
			return startsWithHTTPStatusCode(strings.TrimSpace(rest))
		}
		return false
	}
	// Narrow "upstream" / "gateway" prefix: require ":", 4xx/5xx status, or explicit error/status/returned/failed.
	for _, head := range [...]string{"upstream", "gateway"} {
		if hasPrefixFold(p, head) {
			rest := p[len(head):]
			if strings.HasPrefix(rest, ":") {
				return true
			}
			if len(rest) > 0 && rest[0] == ' ' {
				after := strings.TrimSpace(rest)
				if startsWithHTTPStatusCode(after) || hasPrefixFold(after, "status") ||
					hasPrefixFold(after, "error") || hasPrefixFold(after, "returned") ||
					hasPrefixFold(after, "failed") || strings.HasPrefix(after, "(") {
					return true
				}
			}
			return false
		}
	}
	// Bare HTTP 4xx/5xx status prefix such as "429 {...}" or "503: {...}".
	return startsWithHTTPStatusCode(p)
}

func envelopeHasAccountRestriction(root map[string]any, hasPrefix bool) bool {
	if errVal, ok := root["error"]; ok && errorValueHasAccountRestriction(errVal, 1) {
		return true
	}
	if resp, ok := root["response"].(map[string]any); ok {
		if errVal, ok := resp["error"]; ok && errorValueHasAccountRestriction(errVal, 1) {
			return true
		}
	}
	if typ, ok := root["type"].(string); ok && strings.EqualFold(strings.TrimSpace(typ), "error") {
		if errorObjectHasAccountRestriction(root, 1) {
			return true
		}
	}
	if hasPrefix {
		return errorObjectHasAccountRestriction(root, 1)
	}
	return false
}

func errorValueHasAccountRestriction(v any, depth int) bool {
	if depth > 4 {
		return false
	}
	switch x := v.(type) {
	case string:
		return isAccountRestrictionToken(x)
	case map[string]any:
		return errorObjectHasAccountRestriction(x, depth)
	default:
		return false
	}
}

func errorObjectHasAccountRestriction(obj map[string]any, depth int) bool {
	if depth > 4 {
		return false
	}
	for _, field := range [...]string{"type", "code", "status", "reason", "error_code", "subcode"} {
		if s, ok := obj[field].(string); ok && isAccountRestrictionToken(s) {
			return true
		}
	}
	if nested, ok := obj["error"]; ok && errorValueHasAccountRestriction(nested, depth+1) {
		return true
	}
	if details, ok := obj["details"].([]any); ok {
		for _, item := range details {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			for _, field := range [...]string{"reason", "code", "type", "status"} {
				if s, ok := m[field].(string); ok && isAccountRestrictionToken(s) {
					return true
				}
			}
		}
	}
	return false
}

func isAccountRestrictionToken(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 48 {
		return false
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		case c == '-':
			b.WriteByte('_')
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_':
			b.WriteByte(c)
		default:
			return false
		}
	}
	_, ok := accountRestrictionTokens[b.String()]
	return ok
}
