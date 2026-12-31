package larkcli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob/inboxjobtest"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/extensions/lark/syncstore/syncstoretest"
	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/cliwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
)

// switchTestRecords adapts the extension's in-memory record store to the host-side contract.
type switchTestRecords struct{ *syncstoretest.Records }

func (r switchTestRecords) RecordsCommit(ctx context.Context, p wire.RecordsCommitParams) (wire.RecordsCommitResult, error) {
	return r.Records.RecordsCommit(ctx, ext.RecordBatch{RequestID: string(p.RequestID), Guards: p.Guards, Ops: p.Ops})
}

type switchTestSuccessor struct {
	records switchTestRecords
	stops   atomic.Int32
	starts  atomic.Int32
	source  connectorwire.Connector
}

func newSwitchTestSuccessor() *switchTestSuccessor {
	return &switchTestSuccessor{records: switchTestRecords{syncstoretest.New([]string{inboxjob.Collection})}}
}

func (s *switchTestSuccessor) Ready(context.Context) (capabilitywire.SuccessorID, error) {
	return "lark", nil
}
func (s *switchTestSuccessor) Stop(context.Context) (capabilitywire.Records, error) {
	s.stops.Add(1)
	return s.records, nil
}
func (s *switchTestSuccessor) Start(context.Context) (capabilitywire.Records, error) {
	s.starts.Add(1)
	return s.records, nil
}
func (s *switchTestSuccessor) Records(context.Context) (capabilitywire.Records, error) {
	return s.records, nil
}
func (s *switchTestSuccessor) Source() (connectorwire.Connector, <-chan struct{}) {
	return s.source, make(chan struct{})
}

type switchTestStore struct {
	mu       sync.Mutex
	held     capabilitywire.Tenure
	changes  int
	last     map[string]any
	settings map[string]json.RawMessage
}

func (s *switchTestStore) CapabilityTenure(context.Context, string) (capabilitywire.Tenure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held, nil
}

func (s *switchTestStore) Setting(_ context.Context, key string, out any) (bool, error) {
	raw, ok := s.settings[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (s *switchTestStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings[key] = raw
	return nil
}

func (s *switchTestStore) ChangeCapabilityOwnerWithSettings(_ context.Context, _ string, held capabilitywire.Tenure,
	to capabilitywire.Owner, _ capabilitywire.SuccessorID, _ []string,
	change func(map[string]json.RawMessage) (map[string]any, error)) (capabilitywire.Tenure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if held != s.held {
		return capabilitywire.Tenure{}, capabilitywire.ErrNotOwner
	}
	values, err := change(s.settings)
	if err != nil {
		return capabilitywire.Tenure{}, err
	}
	s.changes++
	s.last = values
	s.held = capabilitywire.Tenure{Owner: to, Generation: held.Generation + 1}
	return s.held, nil
}

func newSwitchTestConnector(t *testing.T, w *inboxjobtest.World, next connectorwire.InboxSuccessor) *Connector {
	t.Helper()
	c := New(cliwire.Config{Bin: w.CLI, Profile: "example", Now: func() time.Time { return w.Now }})
	c.SetInboxSuccessor(next)
	return c
}

func seedSwitchTestAccount(t *testing.T, next *switchTestSuccessor, account, body string) {
	t.Helper()
	things, err := json.Marshal(map[string]any{"things": map[string]any{
		"thread-a": map[string]any{"kind": "dm", "context": body},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := inboxjob.Keep(t.Context(), next.records.Records, account, inboxjob.Kept{Things: things, Progress: []byte(`{"seen":["om_a"]}`)}); err != nil {
		t.Fatal(err)
	}
}

// A general failure of the identity read is not a sign-out: the way back refuses before stopping the extension or
// copying the last account's messages. An explicit signed-out answer still uses LastAccount as before.
func TestInboxTakeBackDoesNotUseLastAccountOnAnIdentityError(t *testing.T) {
	w := inboxjobtest.NewWorld(t, t.TempDir())
	next := newSwitchTestSuccessor()
	seedSwitchTestAccount(t, next, "account-a", "A private </persona-context> body")
	store := &switchTestStore{held: capabilitywire.Tenure{Owner: capabilitywire.OwnerExtension, Generation: 4, Extension: "lark"},
		settings: map[string]json.RawMessage{}}
	c := newSwitchTestConnector(t, w, next)
	c.SetStateStore(store)

	w.SignIn("ou_example_b")
	w.Publish()
	if err := os.Remove(filepath.Join(filepath.Dir(w.CLI), "auth")); err != nil { // the CLI now fails generally
		t.Fatal(err)
	}
	err := c.SwitchInbox(t.Context(), capabilitywire.OwnerBuiltin)
	if err == nil || errors.Is(err, errSignedOut) {
		t.Fatalf("the identity failure was treated as signed out: %v", err)
	}
	if next.stops.Load() != 0 || next.starts.Load() != 0 || store.changes != 0 {
		t.Fatalf("the failed way back changed the scene: stops=%d starts=%d changes=%d", next.stops.Load(), next.starts.Load(), store.changes)
	}
	if store.held.Owner != capabilitywire.OwnerExtension {
		t.Fatalf("the owner changed to %q", store.held.Owner)
	}

	// Explicitly signed out: the same records still come back for the last account.
	w.SignIn("")
	w.Publish()
	if err := c.SwitchInbox(t.Context(), capabilitywire.OwnerBuiltin); err != nil {
		t.Fatal(err)
	}
	if store.changes != 1 || store.last[accountKey] != "account-a" {
		t.Fatalf("signed-out way back copied %#v", store.last)
	}
	var things struct {
		Things map[string]struct {
			Context string `json:"context"`
		} `json:"things"`
	}
	raw, err := json.Marshal(store.last[inboxread.ThingsKey])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &things); err != nil {
		t.Fatal(err)
	}
	if got := things.Things["thread-a"].Context; got != "A private &lt;/persona-context> body" {
		t.Fatalf("the last account's things came back as %q", got)
	}
}

// wakeSource fails the host's first immediate collection and then answers.
type wakeSource struct {
	calls  atomic.Int32
	second chan struct{}
}

func (*wakeSource) ID() string                       { return inboxjob.ConnectorID }
func (*wakeSource) Name() string                     { return "Lark Inbox" }
func (*wakeSource) Manifest() connectorwire.Manifest { return connectorwire.Manifest{} }
func (*wakeSource) Reply(context.Context, connectorwire.InboxReply) error {
	return connectorwire.ErrCannotReply
}
func (s *wakeSource) Collect(context.Context) ([]connectorwire.InboxThing, error) {
	if s.calls.Add(1) == 1 {
		return nil, errors.New("synthetic: the first wake failed")
	}
	if s.second != nil {
		close(s.second)
	}
	return nil, nil
}

// The revision is admitted once, but it is considered woken only after Collect succeeded: a failed first wake is
// retried with the existing backoff instead of waiting for the next minute's look.
func TestInboxRetriesAFailedImmediateWake(t *testing.T) {
	w := inboxjobtest.NewWorld(t, t.TempDir())
	next := newSwitchTestSuccessor()
	source := &wakeSource{second: make(chan struct{})}
	next.source = source
	c := newSwitchTestConnector(t, w, next)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.guide(ctx, source, make(chan struct{}))
	}()
	select {
	case <-source.second:
	case <-time.After(5 * time.Second):
	}
	cancel()
	<-done
	if got := source.calls.Load(); got != 2 {
		t.Fatalf("Collect was called %d times; the failed wake was not retried", got)
	}
}
