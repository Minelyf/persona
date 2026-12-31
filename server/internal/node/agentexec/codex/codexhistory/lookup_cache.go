package codexhistory

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	missAskedEvery = 10 * time.Second
	// MissKeptFor is how long an unqueried rolloutPath miss is retained across full relists.
	MissKeptFor = 2 * time.Minute
)

// RolloutHit is a cached set of rollout paths for one thread ID at a specific
// directory stamp. Fields are unexported to satisfy domainrules.
type RolloutHit struct {
	paths    []string
	dirs     []string
	stamp    []int64
	dirStamp []int64
}

// Paths returns the cached matching rollout paths.
func (h RolloutHit) Paths() []string { return h.paths }

// Dirs returns the parent directories of Paths.
func (h RolloutHit) Dirs() []string { return h.dirs }

// Stamp returns the recent-directory stamp captured when the hit was recorded.
func (h RolloutHit) Stamp() []int64 { return h.stamp }

// DirStamp returns the parent-directory stamps captured when the hit was recorded.
func (h RolloutHit) DirStamp() []int64 { return h.dirStamp }

type rolloutMiss struct {
	stamp []int64
	asked time.Time
}

// LookupResult is the per-id cached state read from LookupCache under the
// caller's lock: any cached hit/miss plus any full-home relist listing for id.
// listedSettled reports whether the relist's directory stamp was settled when
// taken; an unsettled relist can still avoid full-tree globs by checking fresh
// recent-directory names instead of trusting the stamp alone. Fields are
// unexported to satisfy domainrules.
type LookupResult struct {
	hit           RolloutHit
	hitOK         bool
	missStamp     []int64
	missOK        bool
	listed        []string
	listedStamp   []int64
	listedSettled bool
	listedOK      bool
}

// LookupCache tracks rolloutPath hit/miss caches, the latest full-home relist
// index, and recent-directory name listings for one Codex home. Callers
// serialize access under rolloutCache's mutex. Zero value is ready to use.
type LookupCache struct {
	misses        map[string]rolloutMiss
	hits          map[string]RolloutHit
	listedByID    map[string][]string
	listedStamp   []int64
	listedSettled bool
	recentNames   string
	recentStamp   []int64
	relistedAt    time.Time
}

// Lookup returns any cached hit, miss stamp, and full-relist candidates for id,
// refreshing the miss's last-asked timestamp when due.
func (c *LookupCache) Lookup(id string, at time.Time) LookupResult {
	hit, hitOK := c.hits[id]
	missed, ok := c.misses[id]
	if ok && at.Sub(missed.asked) > missAskedEvery {
		missed.asked = at
		c.misses[id] = missed
	}
	res := LookupResult{
		hit:       hit,
		hitOK:     hitOK,
		missStamp: missed.stamp,
		missOK:    ok,
	}
	if c.listedStamp != nil {
		res.listed = c.listedByID[id]
		res.listedStamp = c.listedStamp
		res.listedSettled = c.listedSettled
		res.listedOK = true
	}
	return res
}

// RelistedSince reports whether a full-home relist began after at.
func (c *LookupCache) RelistedSince(at time.Time) bool {
	return c.relistedAt.After(at)
}

// KeepHit records a settled rollout hit unless a full relist began after at.
func (c *LookupCache) KeepHit(id string, at time.Time, paths, dirs []string, stamp, dirStamp []int64) {
	if c.relistedAt.After(at) {
		return
	}
	if c.hits == nil {
		c.hits = map[string]RolloutHit{}
	}
	delete(c.misses, id)
	c.hits[id] = RolloutHit{
		paths:    slices.Clone(paths),
		dirs:     dirs,
		stamp:    slices.Clone(stamp),
		dirStamp: dirStamp,
	}
}

// KeepMiss records a settled rollout miss unless a full relist began after at.
func (c *LookupCache) KeepMiss(id string, at time.Time, stamp []int64) {
	if c.relistedAt.After(at) {
		return
	}
	if c.misses == nil {
		c.misses = map[string]rolloutMiss{}
	}
	delete(c.hits, id)
	asked := at
	if m, ok := c.misses[id]; ok && m.asked.After(asked) {
		asked = m.asked
	}
	c.misses[id] = rolloutMiss{stamp: stamp, asked: asked}
}

// RecentNames returns the cached recent rollout names when stamp matches.
func (c *LookupCache) RecentNames(stamp []int64) (string, bool) {
	return c.recentNames, c.recentStamp != nil && slices.Equal(c.recentStamp, stamp)
}

// HasRecentStamp reports whether recent rollout names have been cached.
func (c *LookupCache) HasRecentStamp() bool {
	return c.recentStamp != nil
}

// SetRecentNames stores recent rollout names for stamp.
func (c *LookupCache) SetRecentNames(names string, stamp []int64) {
	c.recentNames, c.recentStamp = names, stamp
}

// MissIDs returns sorted thread IDs currently recorded as rollout misses.
func (c *LookupCache) MissIDs() []string {
	out := make([]string, 0, len(c.misses))
	for id := range c.misses {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// HasMiss reports whether id is currently recorded as a rollout miss.
func (c *LookupCache) HasMiss(id string) bool {
	_, ok := c.misses[id]
	return ok
}

// AgeMiss shifts a recorded miss's last-asked time backwards by d.
func (c *LookupCache) AgeMiss(id string, d time.Duration) {
	if m, ok := c.misses[id]; ok {
		m.asked = m.asked.Add(-d)
		c.misses[id] = m
	}
}

// UnchangedStamp returns before when before is non-nil and equal to after, or
// nil when a directory changed while a full listing was in progress.
func UnchangedStamp(before, after []int64) []int64 {
	if before != nil && slices.Equal(before, after) {
		return before
	}
	return nil
}

// Relist reconciles cached hits and misses against a full listing of all
// rollout paths on disk, and retains the listing index so subsequent lookups
// for uncached thread IDs avoid redundant full-tree globs. A nil stamp marks a
// torn listing whose directories changed mid-scan and clears the index. When
// settled is false, ResolvePath still verifies recent-directory names instead
// of trusting the stamp alone.
func (c *LookupCache) Relist(all []string, at time.Time, stamp []int64, settled bool, idOf func(string) string) {
	c.relistedAt = at
	listed := buildListedByID(all, idOf)
	c.relistHits(listed)
	if stamp != nil {
		c.listedByID = listed
		c.listedStamp = slices.Clone(stamp)
		c.listedSettled = settled
	} else {
		c.listedByID = nil
		c.listedStamp = nil
		c.listedSettled = false
	}
	if len(c.misses) == 0 {
		return
	}
	names := RolloutNames(all)
	kept := make(map[string]rolloutMiss, len(c.misses))
	for id, m := range c.misses {
		switch {
		case at.Sub(m.asked) > MissKeptFor || strings.Contains(names, "-"+id):
		case settled && stamp != nil:
			kept[id] = rolloutMiss{stamp: c.listedStamp, asked: m.asked}
		default:
			kept[id] = m
		}
	}
	c.misses = kept
}

// ResolvePath resolves id's newest rollout path using cached hit/miss state,
// any settled full-home relist index, and fallback globs across sessions/ and
// archived_sessions/. Callers inject IO and interruption checks so LookupCache
// remains free of node types and locks.
func ResolvePath(
	home, id string,
	lookStamp []int64,
	cached LookupResult,
	interrupted func() bool,
	dirStamps func([]string, bool) []int64,
	matchCached func([]string) []string,
	newest func([]string) string,
	recentNames func() string,
	glob func(string) ([]string, error),
	filterGlob func([]string) []string,
	keepHit func([]string),
	keepMiss func(),
	lookDirs []string,
) string {
	if cached.hitOK {
		var matches []string
		if slices.Equal(dirStamps(cached.hit.Dirs(), true), cached.hit.DirStamp()) {
			matches = matchCached(cached.hit.Paths())
			if interrupted() {
				return ""
			}
		}
		if len(matches) > 0 {
			if slices.Equal(cached.hit.Stamp(), lookStamp) {
				return newest(matches)
			}
			recent := recentNames()
			if interrupted() {
				return ""
			}
			if !strings.Contains(recent, "-"+id) {
				keepHit(matches)
				return newest(matches)
			}
		}
	}
	if cached.missOK && slices.Equal(cached.missStamp, lookStamp) {
		return ""
	}
	if cached.missOK {
		recent := recentNames()
		if interrupted() {
			return ""
		}
		if !strings.Contains(recent, "-"+id) {
			keepMiss()
			return ""
		}
	}
	if cached.listedOK {
		sameSettledStamp := cached.listedSettled && slices.Equal(cached.listedStamp, lookStamp)
		unchanged := sameSettledStamp
		if !unchanged {
			recent := recentNames()
			if interrupted() {
				return ""
			}
			unchanged = !strings.Contains(recent, "-"+id)
		}
		if unchanged {
			if len(cached.listed) == 0 {
				if sameSettledStamp || slices.Equal(dirStamps(lookDirs, false), lookStamp) {
					keepMiss()
				}
				return ""
			}
			if !cached.hitOK {
				matches := matchListedRollouts(home, cached.listed, matchCached, interrupted)
				if interrupted() {
					return ""
				}
				if len(matches) > 0 {
					if slices.Equal(dirStamps(lookDirs, false), lookStamp) {
						keepHit(matches)
					}
					return newest(matches)
				}
			}
		}
	}
	if interrupted() {
		return ""
	}
	matches, _ := glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+"*.jsonl*"))
	matches = filterGlob(matches)
	if interrupted() {
		return ""
	}
	if len(matches) == 0 {
		matches, _ = glob(filepath.Join(home, "archived_sessions", "rollout-*-"+id+"*.jsonl*"))
		matches = filterGlob(matches)
		if interrupted() {
			return ""
		}
	}
	if len(matches) == 0 {
		if slices.Equal(dirStamps(lookDirs, false), lookStamp) {
			keepMiss()
		}
		return ""
	}
	keepHit(matches)
	return newest(matches)
}

func buildListedByID(all []string, idOf func(string) string) map[string][]string {
	if len(all) == 0 || idOf == nil {
		return nil
	}
	listed := make(map[string][]string, len(all))
	for _, p := range all {
		if id := idOf(p); id != "" {
			listed[id] = append(listed[id], p)
		}
	}
	return listed
}

// matchListedRollouts validates listed candidates in the same preference order
// as the fallback globs: sessions/ first, falling back to archived_sessions/
// only when sessions/ has no matching rollout.
func matchListedRollouts(
	home string,
	listed []string,
	matchCached func([]string) []string,
	interrupted func() bool,
) []string {
	archivedDir := filepath.Join(home, "archived_sessions")
	var sessions, archived []string
	for _, p := range listed {
		if filepath.Dir(p) == archivedDir {
			archived = append(archived, p)
		} else {
			sessions = append(sessions, p)
		}
	}
	if len(sessions) > 0 {
		if matches := matchCached(sessions); interrupted() || len(matches) > 0 {
			return matches
		}
	}
	if len(archived) > 0 {
		return matchCached(archived)
	}
	return nil
}

func (c *LookupCache) relistHits(listed map[string][]string) {
	if len(c.hits) == 0 {
		return
	}
	kept := make(map[string]RolloutHit, len(c.hits))
	for id, h := range c.hits {
		paths := listed[id]
		if len(paths) == len(h.paths) && !slices.ContainsFunc(paths, func(p string) bool { return !slices.Contains(h.paths, p) }) {
			kept[id] = h
		}
	}
	c.hits = kept
}
