package inboxjob_test

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob/inboxjobtest"
)

// A config left by an earlier process is not enough for a new process to start collecting. The loop waits past its
// first-round delay with no lark-cli call and no commit; the host's later inbox.collect asks it to take the config and
// it reads and saves at once. This is the process half of the host connector having stopped following the Inbox.
func TestANewProcessWaitsForTheHostToWakeIt(t *testing.T) {
	w := newWorld(t)
	w.Say(inboxjobtest.Direct, "ou_example_peer", "After the restart", "", false, 0)
	w.Publish()
	if _, err := inboxjob.Admit(t.Context(), w.Host, w.Config()); err != nil {
		t.Fatal(err)
	}
	w.Calls()
	commits := w.Commits

	told := make(chan struct{}, 8)
	job := w.start()
	job.Use(telling{w.Host, told})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		job.Loop(ctx)
	}()
	defer func() { cancel(); <-done }()

	time.Sleep(32 * time.Second) // sleep-ok: outlast the real process's 30s first-round timer before asking it
	if calls := w.Calls(); len(calls) != 0 {
		t.Fatalf("the unwoken process ran lark-cli: %q", calls)
	}
	if w.Commits != commits {
		t.Fatalf("the unwoken process saved %d times", w.Commits-commits)
	}

	if _, err := inboxjobtest.Collect(ctx, job); err != nil { // the host's inbox.collect ask
		t.Fatal(err)
	}
	select {
	case <-told:
	case <-time.After(20 * time.Second):
		t.Fatal("the woken process did not finish a round")
	}
	if w.Commits == commits {
		t.Fatal("the woken process did not save what it read")
	}
	if got := w.threads(job); got != inboxjobtest.Direct {
		t.Fatalf("after the host woke it, the process handed over %q", got)
	}
}
