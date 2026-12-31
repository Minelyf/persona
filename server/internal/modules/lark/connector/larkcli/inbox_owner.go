package larkcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/extensions/lark/syncstore"
	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/cliwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/larksyncwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// Who collects the Inbox (docs/extensions/lark-migration.md "Switching the Inbox"). The connector stays the hub's source
// either way. The saved owner alone says whose things it hands on: its own collector's, or the extension's.

// accountKey is the setting with the account (inboxjob.Account) that the collector's two settings were last saved for.
const accountKey = "connector.larkcli.inbox.account"

const (
	guideEvery = time.Minute            // between looks whether the extension's settings are still these
	guideRetry = 100 * time.Millisecond // the first wait after one that failed, as while the program starts
	partWait   = 3 * time.Second        // for the last write of a collection that ends
)

var errNoSource = errors.New("lark-cli Inbox: the extension that collects it is not running")

// succession is the connector's part of who collects.
type succession struct {
	store cliwire.StateStore
	next  connectorwire.InboxSuccessor
	turns turns
	asked chan struct{} // the settings changed
	read  int64         // the tenure whose saved state the collector has
	// follows says for the status, which answers from memory, that the extension has the Inbox.
	follows atomic.Bool

	// What the extension is told and the collector does not say.
	bin         string
	poll        time.Duration
	pages       int
	ownApp      func(context.Context) string
	prefer      string
	gateway     func(context.Context) bool
	hiddenChats []string
	hidesDirect bool
}

// SetStateStore attaches the manager's settings store, where what the collector has read is kept.
func (c *Connector) SetStateStore(store cliwire.StateStore) {
	c.owner.store = store
	c.Collector.SetStateStore(store)
}

// SetInboxSuccessor names the extension that may collect in the connector's place.
func (c *Connector) SetInboxSuccessor(next connectorwire.InboxSuccessor) { c.owner.next = next }

// SetInboxSource says which source has the Inbox beside the Lark gateway, whoever collects.
func (c *Connector) SetInboxSource(prefer string, gateway func(context.Context) bool) {
	c.owner.prefer, c.owner.gateway = prefer, gateway
	c.Collector.SetInboxSource(prefer, gateway)
}

// SetManagedInboxVisibility applies manager.json's central boundary, whoever collects.
func (c *Connector) SetManagedInboxVisibility(chats []string, direct bool) error {
	c.owner.hiddenChats, c.owner.hidesDirect = slices.Clone(chats), direct
	return c.Collector.SetManagedInboxVisibility(chats, direct)
}

// SetOptions changes the options, whoever collects.
func (c *Connector) SetOptions(raw json.RawMessage) error {
	_, publish, err := c.PrepareOptions(raw)
	if err == nil {
		publish()
	}
	return err
}

// PrepareOptions validates options. An extension that collects is told once they are published.
func (c *Connector) PrepareOptions(raw json.RawMessage) (json.RawMessage, func(), error) {
	raw, publish, err := c.Collector.PrepareOptions(raw)
	if err != nil {
		return nil, nil, err
	}
	return raw, func() {
		publish()
		select {
		case c.owner.asked <- struct{}{}:
		default:
		}
	}, nil
}

// tenure is the saved owner. A store without owners has only the connector.
func (c *Connector) tenure(ctx context.Context) (capabilitywire.Tenure, error) {
	if st, ok := c.owner.store.(capabilitywire.TenureReader); ok {
		return st.CapabilityTenure(ctx, larksyncwire.CapabilityInbox)
	}
	return capabilitywire.FirstTenure(), nil
}

// Watch owns the background collection of whoever has the Inbox, and emits the protocol's inbox change event only when it
// produced a new or updated item. The owner is read again after every switch; while it cannot be read nobody collects.
func (c *Connector) Watch(ctx context.Context, changed func(connectorwire.Scope)) error {
	moved := func() {
		if changed != nil {
			changed(connectorwire.ScopeInbox)
		}
	}
	for {
		turn, end := c.owner.turns.begin(ctx)
		if ctx.Err() != nil {
			end()
			return nil
		}
		held, err := c.tenure(turn)
		switch {
		case err != nil:
		case held.Owner == capabilitywire.OwnerExtension:
			err = c.follow(turn, moved)
		default:
			err = c.collect(turn, held, moved)
		}
		over := turn.Err() != nil
		end()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && !over && !errors.Is(err, capabilitywire.ErrNotOwner) {
			return err
		}
	}
}

// Poll is one round of the connector's own collector, for a caller with a schedule of its own. Only the owner has one.
func (c *Connector) Poll(ctx context.Context) (bool, error) {
	held, err := c.tenure(ctx)
	if err != nil {
		return false, err
	}
	if held.Owner == capabilitywire.OwnerExtension {
		return false, capabilitywire.ErrNotOwner
	}
	c.resume(held)
	return c.Collector.Poll(ctx)
}

// collect runs the connector's own collector as the owner held.
func (c *Connector) collect(ctx context.Context, held capabilitywire.Tenure, moved func()) error {
	c.resume(held)
	return c.Collector.Watch(ctx, moved)
}

// resume has the collector go on from what is saved when it last read under another tenure, and save as held alone.
func (c *Connector) resume(held capabilitywire.Tenure) {
	if _, owned := c.owner.store.(capabilitywire.TenureReader); !owned || c.owner.read == held.Generation {
		return
	}
	c.Collector.Forget()
	c.Collector.SetStateStore(&heldStore{StateStore: c.owner.store, account: c.account,
		hold: capabilitywire.Hold{Capability: larksyncwire.CapabilityInbox, Tenure: held}})
	c.owner.read = held.Generation
}

// heldStore saves only while hold is the owner, and says whose the progress is.
type heldStore struct {
	cliwire.StateStore
	hold    capabilitywire.Hold
	account func(context.Context) (string, error)
}

func (s *heldStore) PutSetting(ctx context.Context, key string, value any) error {
	values := map[string]any{key: value}
	if key == inboxread.ProgressKey {
		if account, err := s.account(ctx); err != nil {
			return err
		} else if account != "" {
			values[accountKey] = account
		}
	}
	return capabilitywire.SaveAsOwner(ctx, s.StateStore, &s.hold, values)
}

// account is whose messages lark-cli reads now, "" while nobody is signed in.
func (c *Connector) account(ctx context.Context) (string, error) {
	auth, err := c.runner.AuthStatus(ctx)
	return inboxjob.Account(auth), err
}

// follow keeps the extension's program running with the settings to collect under, until ctx ends. The extension has no
// settings while nobody follows it, and collects nothing then.
func (c *Connector) follow(ctx context.Context, moved func()) error {
	c.Collector.Forget()
	c.owner.read = 0
	if c.owner.next == nil {
		return capabilitywire.ErrNoSuccessor
	}
	c.owner.follows.Store(true)
	defer c.owner.follows.Store(false)
	for ctx.Err() == nil {
		source, replaced := c.owner.next.Source()
		run, stop := context.WithCancel(ctx)
		var parts sync.WaitGroup
		if r, ok := source.(connectorwire.Runner); ok {
			parts.Go(func() { r.Run(run) })
		}
		if e, ok := source.(connectorwire.Events); ok {
			parts.Go(func() {
				_ = e.Watch(run, func(scope connectorwire.Scope) {
					if scope == connectorwire.ScopeInbox {
						moved()
					}
				})
			})
		}
		c.guide(run, source, replaced)
		stop()
		parts.Wait()
	}
	return nil
}

// guide tells the program source what to collect, and again when that changed, until it is replaced or ctx ends.
func (c *Connector) guide(ctx context.Context, source connectorwire.Connector, replaced <-chan struct{}) {
	var admitted, woken int64 // the config written, and the one whose immediate collection succeeded
	retry := guideRetry
	next := time.NewTimer(0)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			if admitted != 0 {
				last, cancel := context.WithTimeout(context.WithoutCancel(ctx), partWait)
				defer cancel()
				if records, err := c.owner.next.Records(last); err == nil {
					_ = inboxjob.Dismiss(last, syncstore.OfHost(records), admitted) // a program that is gone collects nothing either
				}
			}
			return
		case <-replaced:
			return
		case <-c.owner.asked:
		case <-next.C:
		}
		if source == nil {
			continue
		}
		revision, err := c.admit(ctx)
		if err != nil {
			next.Reset(retry)
			retry = min(2*retry, guideEvery)
			continue
		}
		admitted = revision
		if revision != woken { // asking has it look at its settings now, not in a minute
			if _, err = collectFrom(ctx, source); err != nil {
				next.Reset(retry) // the wake was not confirmed; try this revision again with the same backoff
				retry = min(2*retry, guideEvery)
				continue
			}
			woken = revision
		}
		retry = guideRetry
		next.Reset(guideEvery)
	}
}

// admit writes the extension's settings as they are here, and answers their revision.
func (c *Connector) admit(ctx context.Context) (int64, error) {
	records, err := c.owner.next.Records(ctx)
	if err != nil {
		return 0, err
	}
	cfg, err := c.inboxConfig(ctx)
	if err != nil {
		return 0, err
	}
	return inboxjob.Admit(ctx, syncstore.OfHost(records), cfg)
}

func (c *Connector) inboxConfig(ctx context.Context) (inboxjob.Config, error) {
	profile, err := c.runner.ResolveProfile(ctx)
	if err != nil {
		return inboxjob.Config{}, err
	}
	cfg := inboxjob.Config{CLI: c.owner.bin, Profile: profile, Lang: string(c.lang(ctx)), Prefer: c.owner.prefer,
		Gateway: c.owner.gateway != nil && c.owner.gateway(ctx), ExcludeChats: c.owner.hiddenChats, ExcludeDirectChats: c.owner.hidesDirect,
		PollSeconds: int(c.owner.poll / time.Second), PageLimit: c.owner.pages}
	if c.owner.ownApp != nil {
		cfg.OwnApp = c.owner.ownApp(ctx)
	}
	return cfg, json.Unmarshal(c.Collector.Options(), &cfg.Options)
}

func collectFrom(ctx context.Context, source connectorwire.Connector) ([]connectorwire.InboxThing, error) {
	inbox, ok := source.(connectorwire.Inbox)
	if !ok {
		return nil, errNoSource
	}
	return inbox.Collect(ctx)
}

// Collect hands on the owner's things, from memory: Watch has them polled and saved.
func (c *Connector) Collect(ctx context.Context) ([]connectorwire.InboxThing, error) {
	held, err := c.tenure(ctx)
	if err != nil {
		return nil, fmt.Errorf("lark-cli Inbox: %w", err)
	}
	if held.Owner != capabilitywire.OwnerExtension {
		return handOn(hubThings(c.Collector.Collect(ctx)))
	}
	if c.owner.next == nil {
		return nil, errNoSource
	}
	source, _ := c.owner.next.Source()
	things, err := collectFrom(ctx, source)
	// The program may not have seen the present visibility yet.
	return handOn(slices.DeleteFunc(things, c.hidden), err)
}

// hidden says whether a thing of the extension's comes from a chat that may not be read.
func (c *Connector) hidden(thing connectorwire.InboxThing) bool {
	if thing.Kind == "doc" {
		return false // the visibility controls are about chats
	}
	tags := make([]wire.ConnectorTag, len(thing.Tags))
	for i, tag := range thing.Tags {
		tags[i] = wire.ConnectorTag{Key: tag.Key, Value: tag.Value}
	}
	return c.Excluded(wire.ConnectorInboxThing{Kind: thing.Kind, Tags: tags})
}

// handOn is the one way things leave the connector for the hub. It escapes the hub's own context tags in their text: the
// extension does not know those tags, and no message may close the block the hub puts it in.
func handOn(things []connectorwire.InboxThing, err error) ([]connectorwire.InboxThing, error) {
	for i := range things {
		things[i].Context = prompts.ContextBody(things[i].Context)
	}
	return things, err
}

// collectionStatus is what whoever collects says of it: the scopes the sign-in lacks, and a warning.
func (c *Connector) collectionStatus(ctx context.Context) (missing []string, warning string) {
	if !c.owner.follows.Load() {
		return c.MissingScopes(), c.Warning(ctx)
	}
	source, _ := c.owner.next.Source()
	if accounts, ok := source.(connectorwire.Accounts); ok {
		st := accounts.Status(ctx)
		return st.MissingScopes, st.Error
	}
	return nil, errNoSource.Error()
}

// turns lets one collection or one switch work at a time. A switch ends the collection under way and goes first.
type turns struct {
	mu       sync.Mutex
	busy     bool
	stop     context.CancelFunc // of the collection at work
	switches int                // waiting or at work
	moved    chan struct{}      // closed when any of these changed
}

// begin waits for a turn to collect. It lasts until end; its context also ends when a switch wants to work.
func (t *turns) begin(ctx context.Context) (turn context.Context, end func()) {
	turn, stop := context.WithCancel(ctx)
	if !t.take(ctx, func() bool { return t.switches == 0 }, stop) {
		return turn, stop
	}
	return turn, func() { stop(); t.leave(0) }
}

// hold waits until nobody collects and keeps it so until release.
func (t *turns) hold(ctx context.Context) (release func(), err error) {
	t.mu.Lock()
	t.switches++
	if t.stop != nil {
		t.stop()
	}
	t.mu.Unlock()
	if !t.take(ctx, func() bool { return true }, nil) {
		t.mu.Lock()
		t.switches--
		t.wake()
		t.mu.Unlock()
		return nil, ctx.Err()
	}
	return func() { t.leave(1) }, nil
}

func (t *turns) take(ctx context.Context, may func() bool, stop context.CancelFunc) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.busy || !may() {
		if t.moved == nil {
			t.moved = make(chan struct{})
		}
		moved := t.moved
		t.mu.Unlock()
		select {
		case <-moved:
			t.mu.Lock()
		case <-ctx.Done():
			t.mu.Lock()
			return false
		}
	}
	t.busy, t.stop = true, stop
	return true
}

func (t *turns) leave(switches int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.busy, t.stop = false, nil
	t.switches -= switches
	t.wake()
}

func (t *turns) wake() {
	if t.moved != nil {
		close(t.moved)
		t.moved = nil
	}
}
