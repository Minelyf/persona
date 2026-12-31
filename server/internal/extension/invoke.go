package extension

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// invokeHTTP points let a contribution name its own HTTP path for the point owner to call. The platform only carries
// the endpoint: uniqueness, delivery rules and what the request means stay with the contributing extension.

var invokePathPattern = lazyre.New(`^/[a-z0-9_-]+(?:/[a-z0-9_-]+)*$`)

// ValidateInvokePath checks the path a contribution registers for an invoke_http point: an ordinary lowercase
// slash-separated path with no empty, "." or ".." segments and no trailing slash, never a manager-reserved namespace.
func ValidateInvokePath(p string) error {
	if !invokePathPattern.MatchString(p) {
		return fmt.Errorf("must start with / and contain only lowercase letters, digits, '-' and '_' in non-empty segments, without a trailing slash")
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	switch first {
	case "-":
		return fmt.Errorf("the first segment %q is reserved for the manager's own routes", first)
	case "api":
		return fmt.Errorf("the first segment %q is reserved for the hub's own API prefixes", first)
	case "web-bundles":
		return fmt.Errorf("the first segment %q is reserved for hub web-bundle routes", first)
	case "health", "transcription", "meeting-audio":
		return fmt.Errorf("the first segment %q is reserved for manager-only endpoints", first)
	}
	return nil
}

// InvokeHTTPPoints returns the ids of the exported points that allow invoke_path contributions.
func (m *Manifest) InvokeHTTPPoints() []string {
	if m == nil || m.Exports == nil {
		return nil
	}
	var out []string
	for _, ep := range m.Exports.ExtensionPoints {
		if ep.InvokeHTTP {
			out = append(out, ep.ID)
		}
	}
	slices.Sort(out)
	return out
}

// InvokeHTTP reports whether the manifest exports at least one invoke_http point.
func (m *Manifest) InvokeHTTP() bool {
	return len(m.InvokeHTTPPoints()) > 0
}

// invokeEndpoint binds one registered invoke_path to its contribution point ("<owner>.<point>").
type invokeEndpoint struct {
	point string
	path  string
}

// invokeEndpoints lists every invoke_path in m's contributions, sorted by point and path. Malformed items are skipped:
// manifest validation rejects them at install, and a stored manifest therefore only holds valid paths.
func invokeEndpoints(m *Manifest) []invokeEndpoint {
	if m == nil || len(m.Contributes) == 0 {
		return nil
	}
	var out []invokeEndpoint
	for _, name := range sortedKeys(m.Contributes) {
		if _, _, ok := SplitExported(name); !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(m.Contributes[name], &items) != nil {
			continue
		}
		for _, raw := range items {
			var it struct {
				InvokePath string `json:"invoke_path"`
			}
			if json.Unmarshal(raw, &it) != nil || it.InvokePath == "" || ValidateInvokePath(it.InvokePath) != nil {
				continue
			}
			out = append(out, invokeEndpoint{point: name, path: it.InvokePath})
		}
	}
	slices.SortFunc(out, func(a, b invokeEndpoint) int {
		if a.point != b.point {
			return strings.Compare(a.point, b.point)
		}
		return strings.Compare(a.path, b.path)
	})
	return slices.CompactFunc(out, func(a, b invokeEndpoint) bool { return a.point == b.point && a.path == b.path })
}

// InvokeEndpointKeys returns canonical "<owner>.<point>\x00<path>" keys for every valid invoke_path in m's own
// contributions. The separator cannot appear in a point id or path. The keys describe the contributor's manifest and
// do not depend on whether the owner is installed or currently allows invoke_http.
func InvokeEndpointKeys(m *Manifest) []string {
	eps := invokeEndpoints(m)
	if len(eps) == 0 {
		return nil
	}
	out := make([]string, len(eps))
	for i, e := range eps {
		out[i] = e.point + "\x00" + e.path
	}
	return out
}

// invokeEndpointTexts renders endpoints for the permission line, sorted and deduped.
func invokeEndpointTexts(m *Manifest) []string {
	eps := invokeEndpoints(m)
	out := make([]string, len(eps))
	for i, e := range eps {
		out[i] = e.point + " " + e.path
	}
	return out
}

// validateInvokePaths rejects malformed invoke_path values at manifest validation, like other contribution items.
func (m *Manifest) validateInvokePaths() []error {
	var errs []error
	for _, name := range sortedKeys(m.Contributes) {
		if _, _, ok := SplitExported(name); !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(m.Contributes[name], &items) != nil {
			continue
		}
		for _, raw := range items {
			var it struct {
				InvokePath string `json:"invoke_path"`
			}
			if json.Unmarshal(raw, &it) != nil || it.InvokePath == "" {
				continue
			}
			if err := ValidateInvokePath(it.InvokePath); err != nil {
				errs = append(errs, fmt.Errorf("contributes.%s: invoke_path %q: %v", name, it.InvokePath, err))
			}
		}
	}
	return errs
}
