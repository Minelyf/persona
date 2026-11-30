package extension

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/nwverse/persona/sdk/go/wire"
)

// setupGuide holds the validated, immutable guide. Its zero value represents an omitted declaration.
type setupGuide struct {
	spec *wire.SetupGuideSpec
}

func (g *setupGuide) UnmarshalJSON(raw []byte) error {
	// Validate the original JSON so explicit nulls and exact property names are checked against the schema.
	if err := wire.ValidateJSON("SetupGuideSpec", raw); err != nil {
		return fmt.Errorf("setup_guide: %w", err)
	}
	var spec wire.SetupGuideSpec
	// Reject duplicate names before publishing a typed guide that every client reads the same way.
	if err := jsonv2.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("setup_guide: %w", err)
	}
	if strings.TrimSpace(spec.Title) == "" {
		return fmt.Errorf("setup_guide.title: a non-blank title")
	}
	for i, step := range spec.Steps {
		if strings.TrimSpace(step.Title) == "" {
			return fmt.Errorf("setup_guide.steps[%d].title: a non-blank title", i)
		}
		if step.URL != "" && !validSetupGuideURL(step.URL) {
			return fmt.Errorf("setup_guide.steps[%d].url: an absolute https URL with a host and no credentials or whitespace", i)
		}
	}
	g.spec = &spec
	return nil
}

func (g setupGuide) MarshalJSON() ([]byte, error) { return json.Marshal(g.spec) }

// Spec is the immutable guide shared by registry snapshots and detail responses.
func (g setupGuide) Spec() *wire.SetupGuideSpec { return g.spec }

func validSetupGuideURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsRune(raw, '\\') ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	if strings.HasPrefix(u.Host, "[") || strings.ContainsRune(u.Hostname(), ':') {
		addr, err := netip.ParseAddr(u.Hostname())
		return strings.HasPrefix(u.Host, "[") && err == nil && addr.Is6() && addr.Zone() == ""
	}
	return true
}
