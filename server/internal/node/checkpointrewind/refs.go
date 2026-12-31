package checkpointrewind

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	checkpointRefsPrefix = "refs/persona/checkpoints/"
	// staleRefLockAge is the minimum mtime age before a 0-byte loose checkpoint ref .lock file
	// is treated as leftover from a crashed git process. Git holds ref locks only for milliseconds
	// during update-ref, so 15 minutes leaves wide headroom against any live writer.
	staleRefLockAge = 15 * time.Minute
)

// ref is one turn ref under refs/persona/checkpoints/<session>/<turn>.
type ref struct {
	Ref  string
	Hash string
	Turn int64
}

// gitFunc runs Git in dir; env is appended to the command's environment.
type gitFunc func(ctx context.Context, dir string, env []string, args ...string) (string, error)

var repoLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

// Lock serialises one repository across capture, list, restore and prune, so each sees a settled working tree.
func Lock(repo string) func() {
	repoLocks.mu.Lock()
	if repoLocks.m == nil {
		repoLocks.m = map[string]*sync.Mutex{}
	}
	lock := repoLocks.m[repo]
	if lock == nil {
		lock = &sync.Mutex{}
		repoLocks.m[repo] = lock
	}
	repoLocks.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// Refs reads a session's turn refs, oldest first.
func Refs(ctx context.Context, git gitFunc, root, session string) ([]ref, error) {
	prefix := "refs/persona/checkpoints/" + SessionComponent(session) + "/"
	out, err := git(ctx, root, nil, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	var refs []ref
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		turn, err := strconv.ParseInt(filepath.Base(f[0]), 10, 64)
		if err != nil || turn <= 0 {
			continue
		}
		refs = append(refs, ref{Ref: f[0], Hash: f[1], Turn: turn})
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Turn == refs[j].Turn {
			return refs[i].Ref < refs[j].Ref
		}
		return refs[i].Turn < refs[j].Turn
	})
	return refs, nil
}

// Prune deletes all but the newest keep turn refs in one transaction. When a single checkpoint ref
// carries a leftover lock file, prune cleans obviously stale checkpoint ref locks first (when
// commonDir is resolved) and falls back to deleting the remaining unlocked refs if one ref is still
// actively locked, so a single bad lock cannot wedge pruning forever (#51488).
func Prune(ctx context.Context, git gitFunc, gitIn func(context.Context, string, []string, io.Reader, ...string) (string, error), root, session string, keep int) error {
	return pruneWithCommonDir(ctx, git, gitIn, root, "", session, keep)
}

func pruneWithCommonDir(ctx context.Context, git gitFunc, gitIn func(context.Context, string, []string, io.Reader, ...string) (string, error), root, commonDir, session string, keep int) error {
	refs, err := Refs(ctx, git, root, session)
	if err != nil {
		return err
	}
	if keep <= 0 {
		keep = 20
	}
	if len(refs) <= keep {
		return nil
	}
	excess := refs[:len(refs)-keep]
	if commonDir == "" {
		commonDir = resolveCommonDir(ctx, git, root)
	}
	if commonDir != "" {
		cleanStaleSessionRefLocks(commonDir, session, excess, time.Now())
	}
	if err := deleteRefsBatch(ctx, gitIn, root, excess); err == nil {
		return nil
	} else {
		if ctx.Err() != nil || !isRefLockError(err) {
			return summarizeGitError(err)
		}
		if len(excess) == 1 {
			return summarizeGitError(err)
		}
		// One or more refs are still locked (e.g. a fresh .lock held by another git process).
		// Identify locked refs from local lock-file state or per-ref fallback so the remaining
		// excess refs are still pruned rather than accumulating unboundedly.
		return pruneUnlockedFallback(ctx, gitIn, root, commonDir, session, excess, err)
	}
}

func deleteRefsBatch(ctx context.Context, gitIn func(context.Context, string, []string, io.Reader, ...string) (string, error), root string, refs []ref) error {
	var in strings.Builder
	for _, r := range refs {
		fmt.Fprintf(&in, "delete %s %s\n", r.Ref, r.Hash)
	}
	_, err := gitIn(ctx, root, nil, strings.NewReader(in.String()), "update-ref", "--stdin")
	return err
}

func pruneUnlockedFallback(
	ctx context.Context,
	gitIn func(context.Context, string, []string, io.Reader, ...string) (string, error),
	root, commonDir, session string,
	excess []ref,
	batchErr error,
) error {
	var remaining, skipped []ref
	if commonDir != "" {
		for _, r := range excess {
			if hasSessionRefLock(commonDir, session, r.Ref) {
				skipped = append(skipped, r)
			} else {
				remaining = append(remaining, r)
			}
		}
	} else {
		remaining = append(remaining, excess...)
	}

	firstErr := batchErr
	// If the initial failure already named a specific locked ref and we have not excluded it yet,
	// drop it before retrying the batch.
	if locked := extractLockedRef(batchErr); locked != "" {
		remaining, skipped = excludeRef(remaining, skipped, locked)
	}

	// Retry batched deletion while Git identifies a newly locked ref (caps git invocations to
	// O(locked refs) instead of O(total excess refs) when a session has hundreds of old refs).
	for len(remaining) > 0 && ctx.Err() == nil {
		err := deleteRefsBatch(ctx, gitIn, root, remaining)
		if err == nil {
			if len(skipped) == 0 {
				return nil
			}
			return formatPartialPruneError(len(remaining), skipped, firstErr)
		}
		if ctx.Err() != nil || !isRefLockError(err) {
			firstErr = err
			break
		}
		locked := extractLockedRef(err)
		nextRemaining, nextSkipped := excludeRef(remaining, skipped, locked)
		if len(nextRemaining) == len(remaining) {
			firstErr = err
			break
		}
		remaining, skipped = nextRemaining, nextSkipped
		if firstErr == nil {
			firstErr = err
		}
	}

	if len(remaining) == 0 {
		return formatPartialPruneError(0, skipped, firstErr)
	}

	// Final fallback: delete remaining candidates individually when the locked ref name could not
	// be parsed from stderr.
	var deleted int
	failed := append([]ref(nil), skipped...)
	for _, r := range remaining {
		if ctx.Err() != nil {
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			failed = append(failed, r)
			continue
		}
		if err := deleteRefsBatch(ctx, gitIn, root, []ref{r}); err != nil {
			failed = append(failed, r)
			if firstErr == nil {
				firstErr = err
			}
		} else {
			deleted++
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return formatPartialPruneError(deleted, failed, firstErr)
}

func excludeRef(remaining, skipped []ref, target string) ([]ref, []ref) {
	if target == "" {
		return remaining, skipped
	}
	for i, r := range remaining {
		if r.Ref == target {
			out := make([]ref, 0, len(remaining)-1)
			out = append(out, remaining[:i]...)
			out = append(out, remaining[i+1:]...)
			return out, append(skipped, r)
		}
	}
	return remaining, skipped
}

func extractLockedRef(err error) string {
	if err == nil {
		return ""
	}
	const marker = "cannot lock ref '"
	msg := err.Error()
	idx := strings.Index(msg, marker)
	if idx < 0 {
		return ""
	}
	rest := msg[idx+len(marker):]
	end := strings.IndexByte(rest, '\'')
	if end <= 0 {
		return ""
	}
	return rest[:end]
}

func formatPartialPruneError(deleted int, failed []ref, err error) error {
	names := make([]string, 0, min(len(failed), 3))
	for _, r := range failed[:min(len(failed), 3)] {
		names = append(names, r.Ref)
	}
	more := ""
	if len(failed) > len(names) {
		more = fmt.Sprintf(" (+%d more)", len(failed)-len(names))
	}
	return fmt.Errorf("pruned %d refs; skipped %d locked ref(s) [%s%s]: %s",
		deleted, len(failed), strings.Join(names, ", "), more, summarizeGitErrorText(err))
}

func isRefLockError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "packed-refs.lock") {
		return false
	}
	return strings.Contains(msg, "cannot lock ref") &&
		(strings.Contains(msg, ".lock") || strings.Contains(msg, "file exists"))
}

// summarizeGitError strips Git's multi-line lock-file advice template so callers log one concise line.
func summarizeGitError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	summary := summarizeGitErrorText(err)
	if summary == msg {
		return err
	}
	return fmt.Errorf("%s", summary)
}

func summarizeGitErrorText(err error) string {
	if err == nil {
		return ""
	}
	for _, line := range strings.Split(err.Error(), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return strings.TrimSpace(err.Error())
}

func resolveCommonDir(ctx context.Context, git gitFunc, root string) string {
	if git == nil || strings.TrimSpace(root) == "" {
		return ""
	}
	out, err := git(ctx, root, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	common := strings.TrimSpace(out)
	if common == "" {
		return ""
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	return filepath.Clean(common)
}

func sessionCheckpointDir(commonDir, session string) (string, bool) {
	if commonDir == "" || !filepath.IsAbs(commonDir) {
		return "", false
	}
	comp := SessionComponent(session)
	if !refPart(comp) {
		return "", false
	}
	commonClean := filepath.Clean(commonDir)
	checkpointsRoot := filepath.Join(commonClean, "refs", "persona", "checkpoints")
	if !withinDir(commonClean, checkpointsRoot) {
		return "", false
	}
	dir := filepath.Join(checkpointsRoot, comp)
	if !withinDir(checkpointsRoot, dir) {
		return "", false
	}
	return dir, true
}

func checkpointRefLockPath(commonDir, refName string) (baseDir, lockPath string, ok bool) {
	if commonDir == "" || !filepath.IsAbs(commonDir) {
		return "", "", false
	}
	if !strings.HasPrefix(refName, checkpointRefsPrefix) {
		return "", "", false
	}
	rel := strings.TrimPrefix(refName, checkpointRefsPrefix)
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || !refPart(parts[0]) || !refPart(parts[1]) {
		return "", "", false
	}
	commonClean := filepath.Clean(commonDir)
	checkpointsRoot := filepath.Join(commonClean, "refs", "persona", "checkpoints")
	if !withinDir(commonClean, checkpointsRoot) {
		return "", "", false
	}
	sessionDir := filepath.Join(checkpointsRoot, parts[0])
	if !withinDir(checkpointsRoot, sessionDir) {
		return "", "", false
	}
	lockPath = filepath.Join(sessionDir, parts[1]+".lock")
	if !withinDir(sessionDir, lockPath) {
		return "", "", false
	}
	return sessionDir, lockPath, true
}

func hasSessionRefLock(commonDir, session, refName string) bool {
	sessionDir, ok := sessionCheckpointDir(commonDir, session)
	if !ok {
		return false
	}
	gotDir, lockPath, ok := checkpointRefLockPath(commonDir, refName)
	if !ok || filepath.Clean(gotDir) != filepath.Clean(sessionDir) {
		return false
	}
	_, err := os.Lstat(lockPath)
	return err == nil
}

// cleanStaleSessionRefLocks removes obviously stale 0-byte loose ref .lock files strictly within
// <commonDir>/refs/persona/checkpoints/<session>/ for the given refs (and any orphan stale turn
// locks in the same session directory). Symlinks, out-of-bounds paths, non-empty locks, and fresh
// locks are never removed.
func cleanStaleSessionRefLocks(commonDir, session string, refs []ref, now time.Time) {
	sessionDir, ok := sessionCheckpointDir(commonDir, session)
	if !ok {
		return
	}
	seen := make(map[string]bool, len(refs))
	for _, r := range refs {
		gotDir, lockPath, ok := checkpointRefLockPath(commonDir, r.Ref)
		if !ok || filepath.Clean(gotDir) != filepath.Clean(sessionDir) {
			continue
		}
		seen[lockPath] = true
		removeStaleRefLock(sessionDir, lockPath, now)
	}
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".lock") {
			continue
		}
		stem := strings.TrimSuffix(name, ".lock")
		if !refPart(stem) {
			continue
		}
		lockPath := filepath.Join(sessionDir, name)
		if seen[lockPath] {
			continue
		}
		removeStaleRefLock(sessionDir, lockPath, now)
	}
}

// cleanStaleCheckpointRefLock removes one obviously stale loose ref .lock file strictly under
// <commonDir>/refs/persona/checkpoints/<session>/<name>.lock.
func cleanStaleCheckpointRefLock(commonDir, refName string, now time.Time) {
	sessionDir, lockPath, ok := checkpointRefLockPath(commonDir, refName)
	if !ok {
		return
	}
	removeStaleRefLock(sessionDir, lockPath, now)
}

func removeStaleRefLock(sessionDir, lockPath string, now time.Time) bool {
	if !strings.HasSuffix(lockPath, ".lock") {
		return false
	}
	// Verify lockPath is a direct child of sessionDir and neither sessionDir nor any parent is a
	// symlink escaping the checkpoints directory.
	if filepath.Dir(filepath.Clean(lockPath)) != filepath.Clean(sessionDir) {
		return false
	}
	dirInfo, err := os.Lstat(sessionDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	info, err := os.Lstat(lockPath)
	if err != nil {
		return false
	}
	// Only remove regular non-symlink files; never follow or remove a symlink.
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	if !withinDir(sessionDir, lockPath) {
		return false
	}
	// Git's lockfile protocol writes 0 bytes when creating a ref lock before writing the new OID,
	// and crashed kills during lock creation leave 0-byte files. Requiring both 0 bytes and a
	// conservative age avoids disturbing any live writer or unexpected non-empty file.
	if info.Size() != 0 {
		return false
	}
	if now.Sub(info.ModTime()) < staleRefLockAge {
		return false
	}
	return os.Remove(lockPath) == nil
}

// RefName is the hidden ref of one turn.
func RefName(session string, turn int64) string {
	return fmt.Sprintf("refs/persona/checkpoints/%s/%d", SessionComponent(session), turn)
}

// SessionComponent is the session's path-safe ref component.
func SessionComponent(session string) string {
	return sessionComponent(session)
}
