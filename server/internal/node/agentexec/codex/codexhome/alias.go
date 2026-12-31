package codexhome

import (
	"sync"
	"time"
)

// AliasTTL is how long a resolved home alias stays cached before the node
// rechecks whether the home symlink was retargeted.
const AliasTTL = time.Minute

// AliasCache remembers the physical spelling of a home while a list pass runs.
type AliasCache struct {
	mu      sync.Mutex
	home    string
	real    string
	expires time.Time
}

// Resolve returns lookup(home) while the same home remains fresh.
func (c *AliasCache) Resolve(home string, now time.Time, lookup func(string) string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.home != home || !now.Before(c.expires) {
		c.home, c.real, c.expires = home, lookup(home), now.Add(AliasTTL)
	}
	return c.real
}
