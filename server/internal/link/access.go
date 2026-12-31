package link

import (
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// serviceToken belongs to this computer, independent of the hub's device credential.
type serviceToken struct {
	Origin       string `json:"origin"`
	Prefix       string `json:"prefix"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

var (
	accessPrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,62}$`)
	accessValue  = regexp.MustCompile(`^[!-~]+$`)
)

func accessOrigin(u *url.URL) string {
	if u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Opaque != "" ||
		strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") || !accessValue.MatchString(u.Host) {
		return ""
	}
	if strings.ContainsAny(u.Hostname(), "[]:") || strings.HasPrefix(u.Host, "[") {
		if addr, err := netip.ParseAddr(u.Hostname()); err != nil || !addr.Is6() || !strings.HasPrefix(u.Host, "[") {
			return ""
		}
	}
	host := strings.ToLower(u.Host)
	if u.Port() == "" {
		host += ":443"
	} else if !validPort(u.Port()) {
		return ""
	}
	return "https://" + host
}

// Validate again on read so a hand-edited setting cannot broaden the scope or inject headers.
func (a serviceToken) origin() string {
	u, err := url.Parse(a.Origin)
	if err != nil || strings.ContainsAny(a.Origin, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		!accessPrefix.MatchString(a.Prefix) || !accessValue.MatchString(a.ClientID) || !accessValue.MatchString(a.ClientSecret) {
		return ""
	}
	return accessOrigin(u)
}

// SetAccess replaces the gateway token in the private Link configuration.
func SetAccess(path, origin, prefix, id, secret string) error {
	a := serviceToken{Origin: origin, Prefix: prefix, ClientID: id, ClientSecret: secret}
	if a.origin() == "" {
		return NewTextError("link-cli.access_invalid", nil)
	}
	return Update(path, func(c *Config) error {
		c.Access = a
		return nil
	})
}

// ClearAccess removes both values together without disturbing either pairing.
func ClearAccess(path string) error {
	return Update(path, func(c *Config) error {
		c.Access = serviceToken{}
		return nil
	})
}

// AccessOrigin reports only a validated origin, never either credential.
func (c *Config) AccessOrigin() string { return c.Access.origin() }

type gatewayTransport struct {
	*http.Transport
	origin string
	token  serviceToken
}

func (c *Config) withAccess(client *http.Client) *http.Client {
	if c.SystemTrust() && c.Access.Origin != "" {
		if origin := c.Access.origin(); origin != "" {
			client.Transport = &gatewayTransport{client.Transport.(*http.Transport), origin, c.Access}
		}
	}
	return client
}

// Check the final HTTPS request, including WebSocket upgrades. Never put credentials
// on the caller's request, which net/http can reuse as the source of redirect headers.
func (g *gatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if accessOrigin(req.URL) == g.origin && (req.Host == "" || req.Host == req.URL.Host) {
		req = req.Clone(req.Context())
		req.Header.Set(g.token.Prefix+"-Client-Id", g.token.ClientID)
		req.Header.Set(g.token.Prefix+"-Client-Secret", g.token.ClientSecret)
	}
	return g.Transport.RoundTrip(req)
}
