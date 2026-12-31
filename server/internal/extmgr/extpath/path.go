// Package extpath normalizes paths on an extension's own HTTP side for spelling-insensitive checks.
//
//persona:layer library
package extpath

import (
	"net/url"
	"path"
	"strings"
)

// FirstSegment returns the first cleaned path segment of rest (a path after /api/v1/extensions/<id>), decoded by the
// caller when needed. Dot segments and doubled slashes are cleaned first, and the case is ignored, because extension
// HTTP routers commonly ignore case.
func FirstSegment(rest string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(path.Clean("/"+rest), "/"), "/")
	return first
}

// Under reports whether rest is under the named first segment, however the request spelled it.
func Under(rest, segment string) bool {
	return strings.EqualFold(FirstSegment(rest), segment)
}

// Canonical decodes and cleans an extension-HTTP path for spelling-insensitive matching. It accepts either the
// escaped path the hub sends or the decoded path the mux routes; a segment that cannot be unescaped is used as-is.
func Canonical(p string) string {
	decoded, err := url.PathUnescape(p)
	if err != nil {
		decoded = p
	}
	return strings.ToLower(path.Clean("/" + decoded))
}
