package contribsync

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/extension"
)

func TestSame(t *testing.T) {
	type snapshot = map[string][]extension.ExportedContribution
	item := extension.ExportedContribution{Extension: "reader", Item: json.RawMessage(`{"id":"notes"}`)}
	for _, tt := range []struct {
		name string
		a, b snapshot
		want bool
	}{
		{"empty", nil, snapshot{}, true},
		{"identical bytes", snapshot{"sources": {item}}, snapshot{"sources": {{Extension: "reader", Item: json.RawMessage(`{"id":"notes"}`)}}}, true},
		{"added", nil, snapshot{"sources": {item}}, false},
		{"removed", snapshot{"sources": {item}}, nil, false},
		{"point changed", snapshot{"sources": {item}}, snapshot{"other": {item}}, false},
		{"owner changed", snapshot{"sources": {item}}, snapshot{"sources": {{Extension: "other", Item: item.Item}}}, false},
		{"item changed", snapshot{"sources": {item}}, snapshot{"sources": {{Extension: "reader", Item: json.RawMessage(`{"id":"other"}`)}}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Same(tt.a, tt.b); got != tt.want {
				t.Fatalf("Same = %v, want %v", got, tt.want)
			}
		})
	}
}
