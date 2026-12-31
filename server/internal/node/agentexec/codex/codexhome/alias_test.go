package codexhome

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/localpath"
)

func TestAliasCacheRefreshesAfterExpiry(t *testing.T) {
	root := t.TempDir()
	before, after := filepath.Join(root, "before"), filepath.Join(root, "after")
	for _, dir := range []string{before, after} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "home")
	pointLink := func(target string) {
		t.Helper()
		if err := os.Remove(home); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Symlink(target, home); err != nil {
			t.Fatal(err)
		}
	}
	pointLink(before)
	var cache AliasCache
	now := time.Now()
	calls := 0
	lookup := func(path string) string { calls++; return localpath.RealHome(path) }
	first, err := localpath.EvalPathLinks(before)
	if err != nil {
		t.Fatal(err)
	}
	second, err := localpath.EvalPathLinks(after)
	if err != nil {
		t.Fatal(err)
	}
	if got := cache.Resolve(home, now, lookup); got != first {
		t.Fatalf("initial home alias = %q, want %q", got, first)
	}
	pointLink(after)
	if got := cache.Resolve(home, now.Add(AliasTTL-time.Nanosecond), lookup); got != first || calls != 1 {
		t.Fatalf("home alias before expiry = %q with %d resolutions, want %q with one", got, calls, first)
	}
	if got := cache.Resolve(home, now.Add(AliasTTL), lookup); got != second || calls != 2 {
		t.Fatalf("home alias at expiry = %q with %d resolutions, want %q with two", got, calls, second)
	}
}

func TestAliasCacheCachesEmptyResolution(t *testing.T) {
	var cache AliasCache
	now := time.Now()
	home := t.TempDir()
	calls := 0
	lookup := func(string) string { calls++; return "" }
	cache.Resolve(home, now, lookup)
	cache.Resolve(home, now.Add(time.Second), lookup)
	if calls != 1 {
		t.Fatalf("resolved an unchanged home %d times before expiry, want one", calls)
	}
}
