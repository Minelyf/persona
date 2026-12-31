// Package contribsync compares contribution snapshots for the exporter's change events.
//
//persona:layer library
package contribsync

import (
	"bytes"
	"slices"

	"github.com/nwverse/persona/server/internal/extension"
)

// Same reports whether two contribution snapshots are equal: the stable extension/item order and raw items. nil and
// an empty map both mean no contributions.
func Same(a, b map[string][]extension.ExportedContribution) bool {
	if len(a) != len(b) {
		return false
	}
	for point, items := range a {
		other, ok := b[point]
		if !ok || !slices.EqualFunc(items, other, func(a, b extension.ExportedContribution) bool {
			return a.Extension == b.Extension && bytes.Equal(a.Item, b.Item)
		}) {
			return false
		}
	}
	return true
}
