package permissionmodel

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/publicsuffix"

	"github.com/nwverse/persona/server/internal/browsersite"
)

// canonicalOrigin is one normalized HTTP or HTTPS origin. port is zero when the scheme's default
// port is used, so scheme and port comparisons are exact on the canonical representation.
type canonicalOrigin struct {
	scheme string
	host   string
	port   int
}

type originPattern struct {
	origin   canonicalOrigin
	wildcard bool
}

func (o canonicalOrigin) String() string {
	var b strings.Builder
	b.WriteString(o.scheme)
	b.WriteString("://")
	if strings.Contains(o.host, ":") {
		b.WriteByte('[')
		b.WriteString(o.host)
		b.WriteByte(']')
	} else {
		b.WriteString(o.host)
	}
	if o.port != 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(o.port))
	}
	return b.String()
}

func (p originPattern) String() string {
	if !p.wildcard {
		return p.origin.String()
	}
	var b strings.Builder
	b.WriteString(p.origin.scheme)
	b.WriteString("://*.")
	b.WriteString(p.origin.host)
	if p.origin.port != 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(p.origin.port))
	}
	return b.String()
}

func (p originPattern) matches(o canonicalOrigin) bool {
	if o.scheme != p.origin.scheme || o.port != p.origin.port {
		return false
	}
	if !p.wildcard {
		return o.host == p.origin.host
	}
	if net.ParseIP(o.host) != nil {
		return false
	}
	// Boundary-anchored subdomain match: the page host must be strictly below the base host
	// at a label dot, so lookalike suffixes and the apex never match.
	return len(o.host) > len(p.origin.host)+1 && strings.HasSuffix(o.host, "."+p.origin.host)
}

// ParseOrigin canonicalizes raw to an exact HTTP or HTTPS origin of the form
// "scheme://host[:port]". Scheme and host are lowercased, default ports (:80 for http, :443 for
// https) are stripped, and non-default ports are preserved. Only a single trailing "/" is
// accepted as a path; userinfo, backslashes, whitespace or control characters, non-ASCII bytes,
// queries, fragments, host wildcards, malformed hosts, IPv6 brackets around non-IPv6 hosts, and
// malformed or out-of-range ports are rejected. Host validation and IP canonicalization follow
// browsersite.ParseOrigin, extended to the http scheme. Host trailing dots are rejected rather
// than normalized.
func ParseOrigin(raw string) (string, error) {
	o, err := parseCanonicalOrigin(raw)
	if err != nil {
		return "", err
	}
	return o.String(), nil
}

// ParseOriginPattern canonicalizes an exact origin or a boundary-anchored subdomain wildcard
// pattern of the form "scheme://*.host[:port]". The wildcard may only be the whole leftmost DNS
// label, the base host must be a DNS host with a registrable suffix (not an IP literal or public
// suffix), and scheme and non-default port follow the same rules as ParseOrigin.
func ParseOriginPattern(pattern string) (string, error) {
	p, err := parseOriginPattern(pattern)
	if err != nil {
		return "", err
	}
	return p.String(), nil
}

// OriginMatches reports whether rawOrigin, after canonicalization, matches pattern. pattern is
// either an exact canonical HTTP or HTTPS origin or a single leftmost-label subdomain wildcard
// "scheme://*.host[:port]". Scheme and port must match exactly. A wildcard matches strict
// subdomains only (not the apex) and is anchored at a label dot, so "https://*.example.com"
// matches "https://sub.example.com" but never "https://example.com.evil.com",
// "https://evil-example.com", "http://sub.example.com", or "https://sub.example.com:8443".
// Invalid origins and invalid patterns fail closed.
func OriginMatches(rawOrigin, pattern string) bool {
	o, err := parseCanonicalOrigin(rawOrigin)
	if err != nil {
		return false
	}
	p, err := parseOriginPattern(pattern)
	if err != nil {
		return false
	}
	return p.matches(o)
}

// BrowserOriginAllowed canonicalizes rawOrigin and reports whether it matches any allowed origin
// or boundary-anchored wildcard pattern. On success it returns the canonical origin for use in
// EvalRequest and BrowserSitePolicy; browser origin allowlists (including policy scope, vault,
// automation-rule target allowlists, and site lists) must be checked here rather than with
// Evaluate's string allowlist matching. An invalid origin, empty allowlist, or list with no
// matching valid pattern fails closed.
func BrowserOriginAllowed(rawOrigin string, allowed []string) (string, bool) {
	o, err := parseCanonicalOrigin(rawOrigin)
	if err != nil || len(allowed) == 0 {
		return "", false
	}
	for _, pattern := range allowed {
		p, err := parseOriginPattern(pattern)
		if err != nil {
			continue
		}
		if p.matches(o) {
			return o.String(), true
		}
	}
	return "", false
}

// OriginAllowed reports whether rawOrigin is allowed by at least one pattern in allowed.
func OriginAllowed(rawOrigin string, allowed []string) bool {
	_, ok := BrowserOriginAllowed(rawOrigin, allowed)
	return ok
}

func parseCanonicalOrigin(raw string) (canonicalOrigin, error) {
	if err := validateOriginRaw(raw); err != nil {
		return canonicalOrigin{}, err
	}
	if strings.Contains(raw, "*") {
		return canonicalOrigin{}, errors.New("permissionmodel: origin host wildcards are not supported")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return canonicalOrigin{}, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return canonicalOrigin{}, errors.New("permissionmodel: only http and https origins are allowed")
	}
	if u.Opaque != "" {
		return canonicalOrigin{}, errors.New("permissionmodel: opaque origins are not allowed")
	}
	if u.User != nil {
		return canonicalOrigin{}, errors.New("permissionmodel: user information is not allowed")
	}
	if u.Host == "" {
		return canonicalOrigin{}, errors.New("permissionmodel: a host is required")
	}
	if u.Path != "" && u.Path != "/" {
		return canonicalOrigin{}, errors.New("permissionmodel: a path is not allowed")
	}
	if u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return canonicalOrigin{}, errors.New("permissionmodel: a path, query, or fragment is not allowed")
	}
	hostname, port, err := parseOriginAuthority(scheme, u.Host, u.Hostname(), u.Port())
	if err != nil {
		return canonicalOrigin{}, err
	}
	return canonicalOrigin{scheme: scheme, host: hostname, port: port}, nil
}

func parseOriginPattern(pattern string) (originPattern, error) {
	if err := validateOriginRaw(pattern); err != nil {
		return originPattern{}, err
	}
	scheme, rest, ok := strings.Cut(pattern, "://")
	if !ok {
		return originPattern{}, errors.New("permissionmodel: origin pattern requires a scheme")
	}
	scheme = strings.ToLower(scheme)
	if scheme != "http" && scheme != "https" {
		return originPattern{}, errors.New("permissionmodel: only http and https origin patterns are allowed")
	}
	if !strings.HasPrefix(rest, "*.") {
		if strings.Contains(pattern, "*") {
			return originPattern{}, errors.New("permissionmodel: origin host wildcards are not supported here")
		}
		o, err := parseCanonicalOrigin(pattern)
		if err != nil {
			return originPattern{}, err
		}
		return originPattern{origin: o}, nil
	}
	if strings.Count(pattern, "*") != 1 {
		return originPattern{}, errors.New("permissionmodel: only one leftmost wildcard label is allowed")
	}
	authority := rest[2:]
	if slash := strings.IndexByte(authority, '/'); slash >= 0 {
		if slash != len(authority)-1 {
			return originPattern{}, errors.New("permissionmodel: a path is not allowed in an origin pattern")
		}
		authority = authority[:slash]
	}
	if authority == "" {
		return originPattern{}, errors.New("permissionmodel: a host is required")
	}
	if strings.ContainsAny(authority, "[]") {
		return originPattern{}, errors.New("permissionmodel: a wildcard base must be a DNS host")
	}
	host := authority
	portText := ""
	if colon := strings.IndexByte(authority, ':'); colon >= 0 {
		if strings.IndexByte(authority[colon+1:], ':') >= 0 {
			return originPattern{}, errors.New("permissionmodel: invalid port")
		}
		host = authority[:colon]
		portText = authority[colon+1:]
		if portText == "" {
			return originPattern{}, errors.New("permissionmodel: a port after ':' is required")
		}
	}
	host = strings.ToLower(host)
	if host == "" || strings.HasSuffix(host, ".") {
		return originPattern{}, errors.New("permissionmodel: a DNS host is required")
	}
	if net.ParseIP(host) != nil {
		return originPattern{}, errors.New("permissionmodel: a wildcard base must be a DNS host")
	}
	if len(host) > 253 || !browsersite.HostPattern.MatchString(host) {
		return originPattern{}, errors.New("permissionmodel: a DNS host is required")
	}
	if suffix, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil || suffix == "" {
		return originPattern{}, errors.New("permissionmodel: a wildcard base needs a registrable DNS suffix")
	}
	port, err := parseOriginPort(scheme, portText)
	if err != nil {
		return originPattern{}, err
	}
	return originPattern{
		origin:   canonicalOrigin{scheme: scheme, host: host, port: port},
		wildcard: true,
	}, nil
}

func validateOriginRaw(raw string) error {
	if raw == "" {
		return errors.New("permissionmodel: an origin is required")
	}
	if raw != strings.TrimSpace(raw) {
		return errors.New("permissionmodel: surrounding whitespace is not allowed")
	}
	for _, r := range raw {
		if r > unicode.MaxASCII || r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("permissionmodel: whitespace, control, and non-ASCII characters are not allowed")
		}
	}
	if strings.ContainsAny(raw, "\\@%?#") {
		return errors.New("permissionmodel: backslashes, userinfo, percent escapes, queries, and fragments are not allowed")
	}
	return nil
}

func parseOriginAuthority(scheme, hostport, hostname, portText string) (string, int, error) {
	if hostname == "" {
		return "", 0, errors.New("permissionmodel: a host is required")
	}
	if strings.ContainsAny(hostport, "%\\@") || strings.Contains(hostname, "%") {
		return "", 0, errors.New("permissionmodel: ambiguous host syntax is not allowed")
	}
	if strings.Contains(hostname, "*") {
		return "", 0, errors.New("permissionmodel: host wildcards are not supported")
	}
	if strings.HasSuffix(hostname, ".") {
		return "", 0, errors.New("permissionmodel: a host trailing dot is not allowed")
	}
	if strings.HasSuffix(hostport, ":") {
		return "", 0, errors.New("permissionmodel: a port after ':' is required")
	}
	if strings.ContainsAny(hostname, "[]") {
		return "", 0, errors.New("permissionmodel: invalid host brackets")
	}
	bracketed := strings.ContainsAny(hostport, "[]")
	hostname = strings.ToLower(hostname)
	if strings.Contains(hostname, ":") && !bracketed {
		return "", 0, errors.New("permissionmodel: IPv6 addresses must be bracketed")
	}
	if ip := net.ParseIP(hostname); ip == nil {
		if bracketed {
			return "", 0, errors.New("permissionmodel: brackets are only valid around an IPv6 address")
		}
		if len(hostname) > 253 || !browsersite.HostPattern.MatchString(hostname) {
			return "", 0, errors.New("permissionmodel: a DNS host or IP address is required")
		}
	} else {
		if bracketed && !strings.Contains(hostname, ":") {
			return "", 0, errors.New("permissionmodel: brackets are only valid around an IPv6 address")
		}
		hostname = strings.ToLower(ip.String())
	}
	port, err := parseOriginPort(scheme, portText)
	if err != nil {
		return "", 0, err
	}
	return hostname, port, nil
}

func parseOriginPort(scheme, portText string) (int, error) {
	if portText == "" {
		return 0, nil
	}
	if len(portText) > 1 && portText[0] == '0' {
		return 0, errors.New("permissionmodel: a port must not have leading zeros")
	}
	for i := 0; i < len(portText); i++ {
		if portText[i] < '0' || portText[i] > '9' {
			return 0, errors.New("permissionmodel: the port must be numeric")
		}
	}
	n, err := strconv.Atoi(portText)
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("permissionmodel: the port must be between 1 and 65535")
	}
	if n == defaultOriginPort(scheme) {
		return 0, nil
	}
	return n, nil
}

func defaultOriginPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}
