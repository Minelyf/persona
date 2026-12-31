package fleetinventory_test

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/fleetinventory"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestMutedAs(t *testing.T) {
	for _, ids := range []struct{ name, machine, session, space string }{
		{"short", "mac", "s1", "app"},
		{"long", strings.Repeat("m", 128), strings.Repeat("s", 256), strings.Repeat("p", 64)},
		{"unicode", "mächine", "séance", "équipe"},
		{"slashes", "machine/one", "/session/two/", "space/three/"},
		{"empty", "", "", ""},
	} {
		t.Run(ids.name, func(t *testing.T) {
			key, spaceKey := ids.machine+"/"+ids.session, ids.machine+"/"+ids.space
			for _, tc := range []struct {
				name                      string
				sessions, spaces, allowed []string
				space                     string
				want                      bool
			}{
				{"unset", nil, nil, nil, ids.space, false},
				{"nil_lists", nil, nil, nil, ids.space, false},
				{"empty_lists", []string{}, []string{}, nil, ids.space, false},
				{"allowed_only", nil, nil, []string{key}, ids.space, false},
				{"session", []string{key}, nil, nil, ids.space, true},
				{"session_before_allowed", []string{key}, nil, []string{key}, ids.space, true},
				{"space", nil, []string{spaceKey}, nil, ids.space, ids.space != ""},
				{"space_allowed", nil, []string{spaceKey}, []string{key}, ids.space, false},
				{"empty_space", nil, []string{ids.machine + "/"}, nil, "", false},
				{"duplicates", []string{key, key}, []string{spaceKey, spaceKey}, []string{key, key}, ids.space, true},
				{"no_match", []string{"other/agent"}, []string{"other/space"}, []string{"other/agent"}, ids.space, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := fleetinventory.MutedAs(tc.sessions, tc.spaces, tc.allowed, ids.machine, ids.session, tc.space); got != tc.want {
						t.Fatalf("MutedAs = %v, want %v", got, tc.want)
					}
				})
			}
		})
	}
}

func TestMutedSessions(t *testing.T) {
	list := []proto.Session{
		{SessionID: "a", SpaceName: "app"},
		{SessionID: "b", SpaceName: "other"},
		{SessionID: "c", SpaceName: "app"},
	}
	got := fleetinventory.MutedSessions([]string{"mac/a"}, []string{"mac/app"}, nil, "mac", list)
	if len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("MutedSessions = %v, want [a c]", got)
	}
}

var mutedAsBenchmarkResult bool

func BenchmarkMutedAs(b *testing.B) {
	for _, ids := range []struct{ name, machine, session string }{
		{"short", "mac", "s1"},
		{"long", strings.Repeat("m", 64), strings.Repeat("s", 64)},
	} {
		key := ids.machine + "/" + ids.session
		for _, prefs := range []struct {
			name                      string
			sessions, spaces, allowed []string
		}{
			{"empty", nil, nil, nil},
			{"allowed_only", nil, nil, []string{key}},
			{"session", []string{key}, nil, nil},
			{"space", nil, []string{ids.machine + "/app"}, nil},
		} {
			b.Run(ids.name+"/"+prefs.name, func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					mutedAsBenchmarkResult = fleetinventory.MutedAs(prefs.sessions, prefs.spaces, prefs.allowed, ids.machine, ids.session, "app")
				}
			})
		}
	}
}
