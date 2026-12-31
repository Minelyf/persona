package codexhistory

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testResolveWithCache(
	cache *LookupCache,
	home, id string,
	at time.Time,
	lookStamp []int64,
	lookDirs []string,
	livePaths map[string]string, // path -> threadID
	recent string,
	globCalls *int,
	recentCalls *int,
	settled bool,
) string {
	cached := cache.Lookup(id, at)
	return ResolvePath(
		home, id, lookStamp, cached,
		func() bool { return false },
		func(dirs []string, _ bool) []int64 {
			if slices.Equal(dirs, lookDirs) {
				return lookStamp
			}
			out := make([]int64, len(dirs))
			for i := range out {
				out[i] = 100
			}
			return out
		},
		func(paths []string) []string {
			var matched []string
			for _, p := range paths {
				if livePaths[p] == id {
					matched = append(matched, p)
				}
			}
			return matched
		},
		func(matches []string) string { return matches[len(matches)-1] },
		func() string {
			if recentCalls != nil {
				*recentCalls++
			}
			return recent
		},
		func(pattern string) ([]string, error) {
			if globCalls != nil {
				*globCalls++
			}
			var found []string
			wantArchived := strings.Contains(pattern, "archived_sessions")
			for p := range livePaths {
				isArchived := filepath.Dir(p) == filepath.Join(home, "archived_sessions")
				if isArchived != wantArchived {
					continue
				}
				if strings.Contains(filepath.Base(p), "-"+id) {
					found = append(found, p)
				}
			}
			slices.Sort(found)
			return found, nil
		},
		func(matches []string) []string {
			return slices.DeleteFunc(matches, func(p string) bool { return livePaths[p] != id })
		},
		func(matches []string) {
			if !settled {
				return
			}
			dirs := MatchDirs(matches)
			dirStamp := make([]int64, len(dirs))
			for i := range dirStamp {
				dirStamp[i] = 100
			}
			cache.KeepHit(id, at, matches, dirs, lookStamp, dirStamp)
		},
		func() {
			if !settled {
				return
			}
			cache.KeepMiss(id, at, lookStamp)
		},
		lookDirs,
	)
}

func TestLookupCacheRelistIndexAvoidsGlobsForUncachedMissesAndHits(t *testing.T) {
	home := "/codex"
	oldDir := filepath.Join(home, "sessions", "2026", "09", "01")
	archDir := filepath.Join(home, "archived_sessions")
	lookDirs := []string{filepath.Join(home, "sessions", "2026", "12", "31"), archDir}
	stamp := []int64{1000, 2000}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	const (
		oldID  = "11111111-1111-4111-8111-111111111111"
		archID = "22222222-2222-4222-8222-222222222222"
	)
	oldPath := filepath.Join(oldDir, "rollout-2026-09-01T10-00-00-"+oldID+".jsonl")
	archPath := filepath.Join(archDir, "rollout-2026-09-01T10-00-00-"+archID+".jsonl")
	live := map[string]string{
		oldPath:  oldID,
		archPath: archID,
	}

	var cache LookupCache
	cache.Relist([]string{oldPath, archPath}, now, stamp, true, rolloutID)

	globs, recents := 0, 0
	for i := range 200 {
		missingID := fmt.Sprintf("aaaaaaaa-aaaa-4aaa-8aaa-%012x", i)
		if got := testResolveWithCache(&cache, home, missingID, now, stamp, lookDirs, live, "", &globs, &recents, true); got != "" {
			t.Fatalf("missing ID %s resolved to %q", missingID, got)
		}
		if !cache.HasMiss(missingID) {
			t.Fatalf("missing ID %s was not recorded as a miss", missingID)
		}
	}
	if globs != 0 || recents != 0 {
		t.Fatalf("200 uncached misses triggered %d globs and %d recent listings, want 0 and 0", globs, recents)
	}

	if got := testResolveWithCache(&cache, home, oldID, now, stamp, lookDirs, live, "", &globs, &recents, true); got != oldPath {
		t.Fatalf("old rollout = %q, want %q", got, oldPath)
	}
	if got := testResolveWithCache(&cache, home, archID, now, stamp, lookDirs, live, "", &globs, &recents, true); got != archPath {
		t.Fatalf("archived rollout = %q, want %q", got, archPath)
	}
	if globs != 0 || recents != 0 {
		t.Fatalf("uncached hits from settled relist triggered %d globs and %d recent listings, want 0 and 0", globs, recents)
	}
}

func TestLookupCacheRelistIndexHandlesChangedDirsAndNewFiles(t *testing.T) {
	home := "/codex"
	archDir := filepath.Join(home, "archived_sessions")
	todayDir := filepath.Join(home, "sessions", "2026", "12", "31")
	lookDirs := []string{todayDir, archDir}
	relistStamp := []int64{1000, 2000}
	changedStamp := []int64{3000, 2000}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	const (
		freshID   = "33333333-3333-4333-8333-333333333333"
		missingID = "44444444-4444-4444-8444-444444444444"
	)
	freshPath := filepath.Join(todayDir, "rollout-2026-12-31T12-00-01-"+freshID+".jsonl")
	live := map[string]string{freshPath: freshID}
	recent := RolloutNames([]string{freshPath})

	var cache LookupCache
	cache.Relist(nil, now, relistStamp, true, rolloutID)

	// Unrelated directory change: missingID is not in recent names, so zero globs.
	globs, recents := 0, 0
	if got := testResolveWithCache(&cache, home, missingID, now.Add(time.Second), changedStamp, lookDirs, live, recent, &globs, &recents, true); got != "" {
		t.Fatalf("missingID = %q, want empty", got)
	}
	if globs != 0 || recents != 1 {
		t.Fatalf("changed-dir miss triggered %d globs and %d recent checks, want 0 and 1", globs, recents)
	}

	// New rollout in recent names: falls back to glob and finds freshPath.
	globs, recents = 0, 0
	if got := testResolveWithCache(&cache, home, freshID, now.Add(time.Second), changedStamp, lookDirs, live, recent, &globs, &recents, true); got != freshPath {
		t.Fatalf("freshID = %q, want %q", got, freshPath)
	}
	if globs != 1 || recents != 1 {
		t.Fatalf("fresh rollout triggered %d globs and %d recent checks, want 1 and 1", globs, recents)
	}
}

func TestLookupCacheRelistUnsettledVerifiesRecentNames(t *testing.T) {
	home := "/codex"
	todayDir := filepath.Join(home, "sessions", "2026", "12", "31")
	lookDirs := []string{todayDir, filepath.Join(home, "archived_sessions")}
	stamp := []int64{1000, 2000}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	const (
		missingID = "55555555-5555-4555-8555-555555555555"
		racyID    = "56565656-5656-4565-8565-565656565656"
	)
	racyPath := filepath.Join(todayDir, "rollout-2026-12-31T12-00-00-"+racyID+".jsonl")
	live := map[string]string{racyPath: racyID}
	recent := RolloutNames([]string{racyPath})

	var cache LookupCache
	// Seed a settled index first, then overwrite with an unsettled relist (e.g. a file written in the same tick):
	// it must NOT trust stamp equality alone; it must inspect recentNames().
	cache.Relist(nil, now, stamp, true, rolloutID)
	cache.Relist(nil, now.Add(time.Second), stamp, false, rolloutID)

	// Missing ID absent from recentNames: verified via recentNames (1 call), zero per-ID full-tree globs.
	globs, recents := 0, 0
	if got := testResolveWithCache(&cache, home, missingID, now.Add(2*time.Second), stamp, lookDirs, live, recent, &globs, &recents, false); got != "" {
		t.Fatalf("unsettled missing lookup = %q, want empty", got)
	}
	if globs != 0 || recents != 1 {
		t.Fatalf("unsettled missing lookup triggered %d globs and %d recent checks, want 0 and 1", globs, recents)
	}

	// File written in the same mtime tick as the unsettled relist: recentNames sees it and falls back to glob.
	globs, recents = 0, 0
	if got := testResolveWithCache(&cache, home, racyID, now.Add(2*time.Second), stamp, lookDirs, live, recent, &globs, &recents, false); got != racyPath {
		t.Fatalf("unsettled racy lookup = %q, want %q", got, racyPath)
	}
	if globs != 1 || recents != 1 {
		t.Fatalf("unsettled racy lookup triggered %d globs and %d recent checks, want 1 and 1", globs, recents)
	}

	// Torn relist (stamp == nil because a directory changed mid-listing): drops the index and falls back to glob.
	cache.Relist(nil, now.Add(3*time.Second), UnchangedStamp(stamp, []int64{9999, 2000}), true, rolloutID)
	globs, recents = 0, 0
	if got := testResolveWithCache(&cache, home, missingID, now.Add(4*time.Second), stamp, lookDirs, live, recent, &globs, &recents, true); got != "" {
		t.Fatalf("torn relist missing lookup = %q, want empty", got)
	}
	if globs != 2 || recents != 0 {
		t.Fatalf("torn relist triggered %d globs and %d recent checks, want 2 and 0", globs, recents)
	}
}

func TestLookupCacheRelistPrefersSessionsOverArchivedAndHandlesHeaderMismatch(t *testing.T) {
	home := "/codex"
	oldDir := filepath.Join(home, "sessions", "2026", "09", "01")
	archDir := filepath.Join(home, "archived_sessions")
	lookDirs := []string{filepath.Join(home, "sessions", "2026", "12", "31"), archDir}
	stamp := []int64{1000, 2000}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	const (
		parentID = "66666666-6666-4666-8666-666666666666"
		childID  = "77777777-7777-4777-8777-777777777777"
	)
	// A child rollout under sessions/ shares parentID as its filename prefix, while its header names childID.
	// The archived rollout's header names parentID. Listed resolution must skip the mismatched session file
	// and fall through to the archived parent rollout without globbing.
	childPath := filepath.Join(oldDir, "rollout-active-"+parentID+"_"+childID+".jsonl")
	archPath := filepath.Join(archDir, "rollout-2026-09-01T10-00-00-"+parentID+"_"+childID+".jsonl")
	live := map[string]string{
		childPath: childID,
		archPath:  parentID,
	}

	var cache LookupCache
	cache.Relist([]string{childPath, archPath}, now, stamp, true, rolloutID)

	globs := 0
	if got := testResolveWithCache(&cache, home, parentID, now, stamp, lookDirs, live, "", &globs, nil, true); got != archPath {
		t.Fatalf("parent rollout = %q, want archived %q", got, archPath)
	}
	if globs != 0 {
		t.Fatalf("header-mismatched session + archived parent triggered %d globs, want 0", globs)
	}

	// If the listed file vanished before resolution, ResolvePath falls back to glob safely.
	delete(live, archPath)
	delete(cache.hits, parentID)
	globs = 0
	if got := testResolveWithCache(&cache, home, parentID, now, stamp, lookDirs, live, "", &globs, nil, true); got != "" {
		t.Fatalf("vanished rollout = %q, want empty", got)
	}
	if globs != 2 {
		t.Fatalf("vanished listed rollout triggered %d globs, want 2 fallback globs", globs)
	}
}
