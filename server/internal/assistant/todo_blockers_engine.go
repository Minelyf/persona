package assistant

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/topology"
	"github.com/nwverse/persona/server/internal/db"
)

const (
	todoBlockerKindTodoDone   = topology.TodoDone
	todoBlockerKindPRMerged   = topology.PRMerged
	todoBlockerKindManualWait = topology.ManualWait
)

type todoBlockerPRFact struct {
	URL       string    `json:"url"`
	State     string    `json:"state"`
	Merged    bool      `json:"merged,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
}

func (f todoBlockerPRFact) merged() bool {
	return f.Merged || strings.EqualFold(strings.TrimSpace(f.State), "merged")
}

type todoBlockerSharedGroup struct {
	TargetRef  string   `json:"target_ref"`
	Count      int      `json:"count"`
	TodoIDs    []string `json:"todo_ids"`
	BlockerIDs []string `json:"blocker_ids"`
	Kinds      []string `json:"kinds"`
}

// sharedActiveTodoBlockers aggregates active blockers sharing the same target_ref across
// at least 2 distinct to-dos, sorted deterministically by Count descending then TargetRef ascending.
func sharedActiveTodoBlockers(active []db.TodoBlockerRow) []todoBlockerSharedGroup {
	type acc struct {
		todos    map[string]struct{}
		blockers map[string]struct{}
		kinds    map[string]struct{}
	}
	byTarget := make(map[string]*acc)
	for _, b := range active {
		if b.State != "" && b.State != db.TodoBlockerStateActive {
			continue
		}
		target := strings.TrimSpace(b.TargetRef)
		todoID := strings.TrimSpace(b.TodoID)
		if target == "" || todoID == "" {
			continue
		}
		g := byTarget[target]
		if g == nil {
			g = &acc{
				todos:    make(map[string]struct{}),
				blockers: make(map[string]struct{}),
				kinds:    make(map[string]struct{}),
			}
			byTarget[target] = g
		}
		g.todos[todoID] = struct{}{}
		if b.ID != "" {
			g.blockers[b.ID] = struct{}{}
		}
		if b.Kind != "" {
			g.kinds[b.Kind] = struct{}{}
		}
	}

	var out []todoBlockerSharedGroup
	for target, g := range byTarget {
		if len(g.todos) < 2 {
			continue
		}
		todoIDs := make([]string, 0, len(g.todos))
		for id := range g.todos {
			todoIDs = append(todoIDs, id)
		}
		slices.Sort(todoIDs)

		blockerIDs := make([]string, 0, len(g.blockers))
		for id := range g.blockers {
			blockerIDs = append(blockerIDs, id)
		}
		slices.Sort(blockerIDs)

		kinds := make([]string, 0, len(g.kinds))
		for k := range g.kinds {
			kinds = append(kinds, k)
		}
		slices.Sort(kinds)

		out = append(out, todoBlockerSharedGroup{
			TargetRef:  target,
			Count:      len(todoIDs),
			TodoIDs:    todoIDs,
			BlockerIDs: blockerIDs,
			Kinds:      kinds,
		})
	}

	slices.SortFunc(out, func(a, b todoBlockerSharedGroup) int {
		if c := cmp.Compare(b.Count, a.Count); c != 0 {
			return c
		}
		return cmp.Compare(a.TargetRef, b.TargetRef)
	})
	return out
}

func normalizeTodoBlockerPRRef(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	scheme, rest, found := strings.Cut(s, "://")
	if !found {
		return s
	}
	lowerScheme := strings.ToLower(scheme)
	if lowerScheme != "http" && lowerScheme != "https" {
		return s
	}
	end := strings.IndexAny(rest, "/?#")
	authority := rest
	suffix := ""
	if end >= 0 {
		authority = rest[:end]
		suffix = rest[end:]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[:at+1] + strings.ToLower(authority[at+1:])
	} else {
		authority = strings.ToLower(authority)
	}
	return lowerScheme + "://" + authority + suffix
}
