package managedworkspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/repositorywire"
	"github.com/nwverse/persona/server/internal/taskworkspace"
)

type mergeProofStoreFake struct {
	platform.Store
	changed bool
	err     error

	calls       int
	lastManager string
	lastTodo    string
	lastProof   taskworkspace.MergeProof
}

func (f *mergeProofStoreFake) SaveWorkspaceDeliveryMerge(_ context.Context, manager, todo string, proof taskworkspace.MergeProof) (bool, error) {
	f.calls++
	f.lastManager, f.lastTodo, f.lastProof = manager, todo, proof
	return f.changed, f.err
}

func testMergeProof(url string) taskworkspace.MergeProof {
	return taskworkspace.MergeProof{
		Repository: repositorywire.Identity{
			Provider:     "github",
			Path:         "owner/repo",
			CanonicalURL: "https://github.com/owner/repo",
		},
		PRURL:     url,
		HeadOID:   repositorywire.CommitOID("0123456789abcdef0123456789abcdef01234567"),
		ResultOID: repositorywire.CommitOID("fedcba9876543210fedcba9876543210fedcba98"),
		MergedAt:  time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC),
	}
}

func wakeSignaled(w *ReclaimWake) bool {
	select {
	case <-w.channel():
		return true
	default:
		return false
	}
}

func TestSaveWorkspaceDeliveryMergeFirstSaveWakesReclaim(t *testing.T) {
	st := &mergeProofStoreFake{changed: true}
	wake := &ReclaimWake{}
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, format) }

	SaveWorkspaceDeliveryMerge(t.Context(), st, "manager-1", "todo-1", testMergeProof("https://github.com/owner/repo/pull/1"), wake, logf)

	if st.calls != 1 || st.lastManager != "manager-1" || st.lastTodo != "todo-1" {
		t.Fatalf("store call = %d manager=%q todo=%q", st.calls, st.lastManager, st.lastTodo)
	}
	if !wakeSignaled(wake) {
		t.Fatal("changed evidence did not wake reclaim")
	}
	if len(logs) != 0 {
		t.Fatalf("successful save logged: %v", logs)
	}
}

func TestSaveWorkspaceDeliveryMergeUnchangedDoesNotWakeAgain(t *testing.T) {
	st := &mergeProofStoreFake{changed: true}
	wake := &ReclaimWake{}

	SaveWorkspaceDeliveryMerge(t.Context(), st, "manager-1", "todo-1", testMergeProof("https://github.com/owner/repo/pull/1"), wake, nil)
	if !wakeSignaled(wake) {
		t.Fatal("first changed save did not wake reclaim")
	}

	st.changed = false
	SaveWorkspaceDeliveryMerge(t.Context(), st, "manager-1", "todo-1", testMergeProof("https://github.com/owner/repo/pull/1"), wake, nil)
	if wakeSignaled(wake) {
		t.Fatal("unchanged evidence woke reclaim again")
	}
	if st.calls != 2 {
		t.Fatalf("store calls = %d, want 2", st.calls)
	}
}

func TestSaveWorkspaceDeliveryMergeFailureLogsAndDoesNotWake(t *testing.T) {
	st := &mergeProofStoreFake{changed: true, err: errors.New("write failed")}
	wake := &ReclaimWake{}
	var got string
	logf := func(format string, args ...any) { got = format }

	SaveWorkspaceDeliveryMerge(t.Context(), st, "manager-1", "todo-1", testMergeProof("https://github.com/owner/repo/pull/1"), wake, logf)

	if got != "task %s: save workspace merge evidence: %v" {
		t.Fatalf("log format = %q", got)
	}
	if wakeSignaled(wake) {
		t.Fatal("failed save woke reclaim")
	}
}

func TestSaveWorkspaceDeliveryMergeWithoutStoreIsNoOp(t *testing.T) {
	wake := &ReclaimWake{}
	var logged bool
	logf := func(string, ...any) { logged = true }

	SaveWorkspaceDeliveryMerge(t.Context(), nil, "manager-1", "todo-1", testMergeProof("https://github.com/owner/repo/pull/1"), wake, logf)

	if wakeSignaled(wake) || logged {
		t.Fatal("missing store woke reclaim or logged")
	}

	// A store that does not implement the evidence surface behaves the same.
	SaveWorkspaceDeliveryMerge(t.Context(), platform.Store(nil), "manager-1", "todo-1",
		testMergeProof("https://github.com/owner/repo/pull/1"), wake, logf)
	if wakeSignaled(wake) || logged {
		t.Fatal("non-merge store woke reclaim or logged")
	}
}

func TestSaveWorkspaceDeliveryMergeAcceptsNonCanonicalValidProof(t *testing.T) {
	proof := testMergeProof("https://github.com/owner/repo/pull/1/files")
	if !proof.Valid() {
		t.Fatal("fixture proof must be valid")
	}
	if proof.CanonicalDelivery() {
		t.Fatal("fixture URL must be non-canonical for the delivery gate")
	}
	st := &mergeProofStoreFake{changed: true}
	wake := &ReclaimWake{}

	// Evidence persistence must not apply the retired event-confirmation
	// CanonicalDelivery gate: the observation is saved as-is and wakes reclaim.
	SaveWorkspaceDeliveryMerge(t.Context(), st, "manager-1", "todo-1", proof, wake, nil)

	if st.calls != 1 || st.lastProof.PRURL != proof.PRURL {
		t.Fatalf("proof not persisted unchanged: %+v", st.lastProof)
	}
	if !wakeSignaled(wake) {
		t.Fatal("non-canonical valid proof did not wake reclaim")
	}
}
