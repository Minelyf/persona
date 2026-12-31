package checkpointrewind

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func seedTurnRefs(t *testing.T, r *checkpointRepo, session string, count int) string {
	t.Helper()
	head := r.git("rev-parse", "HEAD")
	var in strings.Builder
	for turn := 1; turn <= count; turn++ {
		fmt.Fprintf(&in, "update %s %s\n", RefName(session, int64(turn)), head)
	}
	if _, err := r.GitInput(context.Background(), r.dir, nil, strings.NewReader(in.String()), "update-ref", "--stdin"); err != nil {
		t.Fatalf("seed refs: %v", err)
	}
	return head
}

func makeLockFile(t *testing.T, path string, body []byte, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPruneRemovesStaleRefLockAndDeletesExcessRefs(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-stale"
	seedTurnRefs(t, r, session, 6)

	staleLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "2.lock")
	orphanStaleLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "99.lock")
	staleTime := time.Now().Add(-staleRefLockAge - time.Hour)
	makeLockFile(t, staleLock, nil, staleTime)
	makeLockFile(t, orphanStaleLock, nil, staleTime)

	// A stale lock outside refs/persona/checkpoints/<session>/ must never be touched.
	otherLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", "other-session", "1.lock")
	makeLockFile(t, otherLock, nil, staleTime)
	branchLock := filepath.Join(r.dir, ".git", "refs", "heads", "unrelated.lock")
	makeLockFile(t, branchLock, nil, staleTime)

	if err := Prune(context.Background(), r.Git, r.GitInput, r.dir, session, 2); err != nil {
		t.Fatalf("Prune with stale lock: %v", err)
	}

	refs := refsNow(t, r, session)
	if len(refs) != 2 || refs[0].Turn != 5 || refs[1].Turn != 6 {
		t.Fatalf("refs after prune = %+v; want turns 5 and 6", refs)
	}
	for _, removed := range []string{staleLock, orphanStaleLock} {
		if _, err := os.Lstat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale lock %s should be removed (lstat=%v)", removed, err)
		}
	}
	for _, untouched := range []string{otherLock, branchLock} {
		if _, err := os.Lstat(untouched); err != nil {
			t.Fatalf("unrelated lock %s was unexpectedly removed (lstat=%v)", untouched, err)
		}
	}
}

func TestPrunePreservesFreshLockAndPrunesUnlockedExcessRefs(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-fresh"
	seedTurnRefs(t, r, session, 6)

	freshLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "2.lock")
	makeLockFile(t, freshLock, nil, time.Now())

	// Also verify a non-empty lock is never deleted even when old.
	nonEmptyOldLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "3.lock")
	makeLockFile(t, nonEmptyOldLock, []byte("in-progress"), time.Now().Add(-24*time.Hour))

	err := Prune(context.Background(), r.Git, r.GitInput, r.dir, session, 2)
	if err == nil {
		t.Fatal("Prune with fresh/non-empty locks = nil; want partial-prune error")
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("Prune error should be concise single line without git multi-line advice, got:\n%s", err.Error())
	}
	if !strings.Contains(err.Error(), "pruned 2 refs; skipped 2 locked ref(s)") {
		t.Fatalf("unexpected partial-prune error: %v", err)
	}

	// Both locks must still exist intact.
	if _, statErr := os.Lstat(freshLock); statErr != nil {
		t.Fatalf("fresh lock was deleted: %v", statErr)
	}
	if data, readErr := os.ReadFile(nonEmptyOldLock); readErr != nil || string(data) != "in-progress" {
		t.Fatalf("non-empty old lock changed: data=%q err=%v", data, readErr)
	}

	// Excess turns 1 and 4 must have been pruned, leaving locked 2, 3 and kept 5, 6.
	refs := refsNow(t, r, session)
	gotTurns := make([]int64, len(refs))
	for i, item := range refs {
		gotTurns[i] = item.Turn
	}
	wantTurns := []int64{2, 3, 5, 6}
	if fmt.Sprint(gotTurns) != fmt.Sprint(wantTurns) {
		t.Fatalf("remaining turns = %v; want %v", gotTurns, wantTurns)
	}
}

func TestPruneFallbackDeletesIndividuallyWhenCommonDirUnavailable(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-race"
	seedTurnRefs(t, r, session, 5)

	freshLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "2.lock")
	makeLockFile(t, freshLock, nil, time.Now())

	// Simulate rev-parse --git-common-dir failing so Prune exercises the per-ref fallback path.
	gitNoCommon := func(ctx context.Context, dir string, env []string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "rev-parse" && args[1] == "--git-common-dir" {
			return "", errors.New("rev-parse unavailable")
		}
		return r.Git(ctx, dir, env, args...)
	}

	err := Prune(context.Background(), gitNoCommon, r.GitInput, r.dir, session, 2)
	if err == nil {
		t.Fatal("Prune with locked ref and unavailable commonDir = nil; want error")
	}
	if !strings.Contains(err.Error(), "pruned 2 refs; skipped 1 locked ref(s)") {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if _, statErr := os.Lstat(freshLock); statErr != nil {
		t.Fatalf("fresh lock should remain intact: %v", statErr)
	}
	refs := refsNow(t, r, session)
	gotTurns := make([]int64, len(refs))
	for i, item := range refs {
		gotTurns[i] = item.Turn
	}
	if fmt.Sprint(gotTurns) != "[2 4 5]" {
		t.Fatalf("remaining turns = %v; want [2 4 5]", gotTurns)
	}
}

func TestStaleRefLockCleanupRefusesSymlinkAndOutOfBoundsPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	commonDir := filepath.Join(r.dir, ".git")
	outsideDir := t.TempDir()
	staleTime := time.Now().Add(-staleRefLockAge - time.Hour)

	// 1. Symlink masquerading as a .lock file pointing to a stale 0-byte file outside the repo.
	victim := filepath.Join(outsideDir, "victim.lock")
	makeLockFile(t, victim, nil, staleTime)
	sessionDir := filepath.Join(commonDir, "refs", "persona", "checkpoints", "session-sym")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkLock := filepath.Join(sessionDir, "1.lock")
	if err := os.Symlink(victim, symlinkLock); err != nil {
		t.Fatal(err)
	}
	cleanStaleSessionRefLocks(commonDir, "session-sym", []ref{{Ref: RefName("session-sym", 1)}}, time.Now())
	if _, err := os.Lstat(symlinkLock); err != nil {
		t.Fatalf("symlink .lock should never be removed: %v", err)
	}
	if _, err := os.Lstat(victim); err != nil {
		t.Fatalf("symlink target outside repo should never be removed: %v", err)
	}

	// 2. Session directory itself is a symlink escaping refs/persona/checkpoints/.
	escapedDir := filepath.Join(outsideDir, "escaped-session")
	escapedLock := filepath.Join(escapedDir, "1.lock")
	makeLockFile(t, escapedLock, nil, staleTime)
	symlinkSessionDir := filepath.Join(commonDir, "refs", "persona", "checkpoints", "session-dir-sym")
	if err := os.Symlink(escapedDir, symlinkSessionDir); err != nil {
		t.Fatal(err)
	}
	cleanStaleSessionRefLocks(commonDir, "session-dir-sym", []ref{{Ref: RefName("session-dir-sym", 1)}}, time.Now())
	if _, err := os.Lstat(escapedLock); err != nil {
		t.Fatalf("lock inside symlinked session directory must never be removed: %v", err)
	}

	// 3. Path traversal / non-checkpoint ref names must be rejected.
	outsideTraversal := filepath.Join(commonDir, "refs", "persona", "escape.lock")
	makeLockFile(t, outsideTraversal, nil, staleTime)
	cleanStaleCheckpointRefLock(commonDir, "refs/persona/checkpoints/../escape", time.Now())
	cleanStaleCheckpointRefLock(commonDir, "refs/heads/main", time.Now())
	cleanStaleCheckpointRefLock(commonDir, "refs/persona/checkpoints/session-sym/nested/1", time.Now())
	if _, err := os.Lstat(outsideTraversal); err != nil {
		t.Fatalf("traversal target was removed: %v", err)
	}

	// 4. Symlinked checkpoints parent escaping commonDir must also be rejected.
	escapedRoot := filepath.Join(outsideDir, "escaped-checkpoints")
	escapedRootLock := filepath.Join(escapedRoot, "s1", "1.lock")
	makeLockFile(t, escapedRootLock, nil, staleTime)
	fakeCommon := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeCommon, "refs", "persona"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(escapedRoot, filepath.Join(fakeCommon, "refs", "persona", "checkpoints")); err != nil {
		t.Fatal(err)
	}
	cleanStaleSessionRefLocks(fakeCommon, "s1", []ref{{Ref: RefName("s1", 1)}}, time.Now())
	if _, err := os.Lstat(escapedRootLock); err != nil {
		t.Fatalf("lock under symlinked checkpoints root was removed: %v", err)
	}
}

func TestPruneDoesNotBypassPackedRefsLock(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-packed"
	seedTurnRefs(t, r, session, 4)
	r.git("pack-refs", "--all")

	packedLock := filepath.Join(r.dir, ".git", "packed-refs.lock")
	makeLockFile(t, packedLock, nil, time.Now().Add(-24*time.Hour))

	var updateRefCalls atomic.Int32
	countingGitIn := func(ctx context.Context, dir string, env []string, in io.Reader, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "update-ref" {
			updateRefCalls.Add(1)
		}
		return r.GitInput(ctx, dir, env, in, args...)
	}

	err := Prune(context.Background(), r.Git, countingGitIn, r.dir, session, 2)
	if err == nil {
		t.Fatal("Prune with packed-refs.lock = nil; want error")
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("expected concise single-line error, got:\n%s", err.Error())
	}
	if got := updateRefCalls.Load(); got != 1 {
		t.Fatalf("update-ref calls with packed-refs.lock = %d; want 1 (no per-ref fallback)", got)
	}
	if _, statErr := os.Lstat(packedLock); statErr != nil {
		t.Fatalf("packed-refs.lock must never be removed: %v", statErr)
	}
}

func TestPruneNormalPathUsesSingleBatchUpdateRefTransaction(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-batch"
	seedTurnRefs(t, r, session, 6)

	var updateRefCalls atomic.Int32
	countingGitIn := func(ctx context.Context, dir string, env []string, in io.Reader, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "update-ref" {
			updateRefCalls.Add(1)
		}
		return r.GitInput(ctx, dir, env, in, args...)
	}

	if err := Prune(context.Background(), r.Git, countingGitIn, r.dir, session, 2); err != nil {
		t.Fatalf("Prune normal path: %v", err)
	}
	if got := updateRefCalls.Load(); got != 1 {
		t.Fatalf("update-ref invocations = %d; want 1 single batch transaction", got)
	}
	refs := refsNow(t, r, session)
	if len(refs) != 2 || refs[0].Turn != 5 || refs[1].Turn != 6 {
		t.Fatalf("refs after batch prune = %+v; want turns 5 and 6", refs)
	}
}

func TestCaptureRecoversStaleRefLockDuringCreateAndPrune(t *testing.T) {
	r := newCheckpointRepo(t, map[string]string{"a.txt": "start\n"})
	const session = "session-capture-stale"
	seedTurnRefs(t, r, session, 4)

	staleTime := time.Now().Add(-staleRefLockAge - time.Hour)
	// Stale lock on an old ref slated for pruning AND on the next turn ref to be created.
	oldLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "1.lock")
	nextLock := filepath.Join(r.dir, ".git", "refs", "persona", "checkpoints", session, "5.lock")
	makeLockFile(t, oldLock, nil, staleTime)
	makeLockFile(t, nextLock, nil, staleTime)

	r.write("a.txt", "turn 5\n")
	if _, err := r.capture(snapshot{cwd: r.dir, session: session, turn: 5, limits: limits{keep: 2}}); err != nil {
		t.Fatalf("capture with stale locks failed: %v", err)
	}
	refs := refsNow(t, r, session)
	if len(refs) != 2 || refs[0].Turn != 4 || refs[1].Turn != 5 {
		t.Fatalf("refs after capture = %+v; want turns 4 and 5", refs)
	}
	if _, err := os.Lstat(oldLock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale prune lock remains: %v", err)
	}
	if _, err := os.Lstat(nextLock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale create lock remains: %v", err)
	}
}

func TestDropBrokenRecoversStaleCheckpointRefLock(t *testing.T) {
	dir, port, _ := committedRepo(t)
	brokenRef := "refs/persona/checkpoints/session-broken/9"
	writeRefFile(t, dir, brokenRef, missingCommit)
	staleLock := filepath.Join(dir, ".git", filepath.FromSlash(brokenRef)+".lock")
	makeLockFile(t, staleLock, nil, time.Now().Add(-staleRefLockAge-time.Hour))

	dropped, err := DropBroken(context.Background(), port.Git, gitStdin, dir)
	if err != nil {
		t.Fatalf("DropBroken with stale lock: %v", err)
	}
	if len(dropped) != 1 || dropped[0] != brokenRef {
		t.Fatalf("dropped = %v; want [%s]", dropped, brokenRef)
	}
	if got := refValue(t, port, brokenRef); got != "" {
		t.Fatalf("broken ref still present: %q", got)
	}
}
