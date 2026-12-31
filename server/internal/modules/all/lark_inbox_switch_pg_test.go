//go:build !persona_without_task_workspace && !persona_without_lark && !persona_core_only

package all

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob/inboxjobtest"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/cliwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/larksyncwire"
	larkconnector "github.com/nwverse/persona/server/internal/modules/lark/connector/larkcli"
)

// These tests give the Inbox to the extension's own job and take it back, over the real settings and record storage. The
// job runs when the test says so. lark_inbox_process_pg_test.go has it as a program of a running manager.

const (
	inboxOwner = "ou_example_user"
	inboxPeer  = "ou_example_peer"
	closingTag = "</persona-context>"
)

// inboxProgram is the extension's side: its storage and, while it runs, its job.
type inboxProgram struct {
	now func() time.Time

	mu       sync.Mutex
	records  *extensionRecords
	job      *inboxjob.Job
	replaced chan struct{}
	asked    chan struct{} // the host asked for the things
	stopping func()        // in the next Stop, once nothing collects any more
	broken   bool          // it does not start
}

func newInboxProgram(t testing.TB, d *db.DB, now func() time.Time) *inboxProgram {
	t.Helper()
	at := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	rec := extension.Record{ID: "lark", Source: extension.SourceInstalled, Version: "1.0.0", Manifest: json.RawMessage(`{"id":"lark"}`), Enabled: true, InstalledAt: at, UpdatedAt: at,
		Granted: extension.Permissions{Storage: &extension.StoragePermission{Records: []string{inboxjob.Collection}}}}
	if err := d.PutExtension(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	p := &inboxProgram{now: now, replaced: make(chan struct{}), asked: make(chan struct{}, 1), records: &extensionRecords{d, extension.StorageScope{
		Plugin: rec.StorageKey(), PublicID: rec.ID, InstalledAt: at, UpdatedAt: at, Granted: rec.Granted.Storage}}}
	if _, err := p.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return p
}

type inboxProgramHost struct{ *extensionRecords }

func (inboxProgramHost) ConnectorChanged(string, string) error { return nil }

// run is the next process of the storage, with a job or without. The one before can no longer write.
func (p *inboxProgram) run(ctx context.Context, job bool) (capabilitywire.Records, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next, err := p.records.restart(ctx)
	if err != nil {
		return nil, err
	}
	p.records, p.job = next, nil
	if job {
		p.job = inboxjob.New(p.now)
		p.job.Use(inboxProgramHost{next})
	}
	close(p.replaced)
	p.replaced = make(chan struct{})
	return pgWireRecords{next}, nil
}

func (p *inboxProgram) Ready(context.Context) (capabilitywire.SuccessorID, error) { return "lark", nil }
func (p *inboxProgram) Stop(ctx context.Context) (capabilitywire.Records, error) {
	if hook := p.stopping; hook != nil {
		p.stopping = nil
		hook()
	}
	return p.run(ctx, false)
}
func (p *inboxProgram) Start(ctx context.Context) (capabilitywire.Records, error) {
	if p.broken {
		return nil, errors.New("synthetic: it does not start")
	}
	return p.run(ctx, true)
}
func (p *inboxProgram) Records(context.Context) (capabilitywire.Records, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job == nil {
		return nil, capabilitywire.ErrNoSuccessor
	}
	return pgWireRecords{p.records}, nil
}
func (p *inboxProgram) Source() (connectorwire.Connector, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job == nil {
		return nil, p.replaced
	}
	return inboxSource{p, p.job}, p.replaced
}

// inboxSource is the running job as the hub reaches it.
type inboxSource struct {
	p   *inboxProgram
	job *inboxjob.Job
}

func (inboxSource) ID() string                       { return inboxjob.ConnectorID }
func (inboxSource) Name() string                     { return "Lark Inbox" }
func (inboxSource) Manifest() connectorwire.Manifest { return connectorwire.Manifest{} }
func (inboxSource) Reply(context.Context, connectorwire.InboxReply) error {
	return connectorwire.ErrCannotReply
}
func (s inboxSource) Collect(ctx context.Context) ([]connectorwire.InboxThing, error) {
	things, err := inboxjobtest.Collect(ctx, s.job)
	if err != nil {
		return nil, err
	}
	select {
	case s.p.asked <- struct{}{}:
	default:
	}
	raw, _ := json.Marshal(things)
	var out []connectorwire.InboxThing
	return out, json.Unmarshal(raw, &out)
}

// inboxHub is the connector of a hub over a store. next nil: the Inbox never changes hands.
type inboxHub struct {
	t     testing.TB
	w     *inboxjobtest.World
	store cliwire.StateStore
	next  *inboxProgram
	c     *larkconnector.Connector
	watch func() // ends Watch
}

func (h *inboxHub) start(options inboxread.InboxOptions) {
	h.t.Helper()
	h.stop()
	h.c = larkconnector.New(cliwire.Config{Bin: h.w.CLI, Profile: "example", Now: func() time.Time { return h.w.Now }})
	h.c.SetStateStore(h.store)
	h.c.SetInboxSource("cli", nil)
	if h.next != nil {
		h.c.SetInboxSuccessor(h.next)
	}
	raw, _ := json.Marshal(options)
	if err := h.c.SetOptions(raw); err != nil {
		h.t.Fatal(err)
	}
}

func (h *inboxHub) stop() {
	if h.watch != nil {
		h.watch()
		h.watch = nil
	}
}

func (h *inboxHub) owner() capabilitywire.Tenure {
	h.t.Helper()
	st, ok := h.store.(capabilitywire.TenureReader)
	if !ok {
		return capabilitywire.FirstTenure()
	}
	held, err := st.CapabilityTenure(context.Background(), larksyncwire.CapabilityInbox)
	if err != nil {
		h.t.Fatal(err)
	}
	return held
}

// follow has the hub follow the extension, until the job has been asked under the present settings.
func (h *inboxHub) follow() {
	h.t.Helper()
	if h.watch != nil {
		return
	}
	select {
	case <-h.next.asked:
	default:
	}
	ctx, cancel := context.WithCancel(i18n.With(context.Background(), i18n.En))
	done := make(chan error, 1)
	go func() { done <- h.c.Watch(ctx, nil) }()
	h.watch = func() { cancel(); <-done }
	select {
	case <-h.next.asked:
	case err := <-done:
		h.t.Fatalf("following the extension ended: %v", err)
	case <-time.After(30 * time.Second):
		h.t.Fatal("the extension was not asked under its settings")
	}
}

// round is one round of whoever has the Inbox, and what the hub is handed after it.
func (h *inboxHub) round() ([]connectorwire.InboxThing, error) {
	h.t.Helper()
	ctx := i18n.With(context.Background(), i18n.En)
	var err error
	if h.owner().Owner == capabilitywire.OwnerExtension {
		h.follow()
		h.next.mu.Lock()
		job := h.next.job
		h.next.mu.Unlock()
		err = job.Round(ctx)
	} else {
		_, err = h.c.Poll(ctx)
	}
	things, collectErr := h.c.Collect(ctx)
	if collectErr != nil {
		h.t.Fatal(collectErr)
	}
	for _, thing := range things {
		if strings.Contains(thing.Context, closingTag) {
			h.t.Fatalf("%s: the hub was handed a tag that closes its own block", thing.Thread)
		}
	}
	return things, err
}

func (h *inboxHub) switchTo(to capabilitywire.Owner) {
	h.t.Helper()
	h.stop()
	if err := h.c.SwitchInbox(context.Background(), to); err != nil {
		h.t.Fatal(err)
	}
	if got := h.owner(); got.Owner != to {
		h.t.Fatalf("the owner is %+v", got)
	}
}

func newInboxHub(t *testing.T) *inboxHub {
	t.Helper()
	d, w := storageDB(t), inboxjobtest.NewWorld(t, t.TempDir())
	h := &inboxHub{t: t, w: w, store: d, next: newInboxProgram(t, d, func() time.Time { return w.Now })}
	h.start(w.Config().Options)
	t.Cleanup(func() { h.stop() })
	return h
}

func (h *inboxHub) threads() string {
	h.t.Helper()
	things, err := h.round()
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, thing := range things {
		out = append(out, strings.TrimPrefix(thing.Thread, "larkcli:chat:"))
	}
	return strings.Join(out, " ")
}

func (h *inboxHub) saved(key string) string {
	h.t.Helper()
	var raw json.RawMessage
	if _, err := h.store.Setting(context.Background(), key, &raw); err != nil {
		h.t.Fatal(err)
	}
	return string(raw)
}

// A hub whose Inbox goes to the extension and back, at any time and any number of times, hands on what a hub does whose
// Inbox never moves: the same chats with the same words after every round, every comment, and in the end the same progress.
func TestInboxSwitchParityRapid(t *testing.T) {
	d := storageDB(t)
	root, n := t.TempDir(), 0
	rapid.Check(t, func(rt *rapid.T) {
		n++
		if err := d.TruncateForTest(context.Background()); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, fmt.Sprint(n))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		w := inboxjobtest.NewWorld(t, dir)
		options := w.Config().Options
		moves := &inboxHub{t: t, w: w, store: d, next: newInboxProgram(t, d, func() time.Time { return w.Now })}
		stays := &inboxHub{t: t, w: w, store: inboxjobtest.Settings{}}
		moves.start(options)
		stays.start(options)
		defer moves.stop()
		var log []string
		comments := [2]map[string]string{{}, {}}
		compare := func() {
			w.Publish()
			theirs, wantErr := stays.round()
			ours, err := moves.round()
			if (err == nil) != (wantErr == nil) {
				rt.Fatalf("%q\nthe hub with switches: %v; without: %v", log, err, wantErr)
			}
			var chats [2]string
			for i, things := range [][]connectorwire.InboxThing{ours, theirs} {
				for _, thing := range things {
					if thing.Kind == "doc" { // what was read of a document is in memory: whoever begins reads its open comments again
						comments[i][thing.Thread+" "+thing.Last] = thing.Context
						continue
					}
					raw, _ := json.Marshal(thing)
					chats[i] += string(raw) + "\n"
				}
			}
			// While Lark fails, whoever has just begun hands on nothing, as after a restart: the hub keeps what it had.
			if err == nil && chats[0] != chats[1] {
				rt.Fatalf("%q\nthe hub with switches is handed\n%s\nwant\n%s", log, chats[0], chats[1])
			}
			for key, context := range comments[1] {
				if comments[0][key] != context {
					rt.Fatalf("%q\nthe hub with switches lost the comment %s", log, key)
				}
			}
			for key := range comments[0] {
				if _, ok := comments[1][key]; !ok {
					rt.Fatalf("%q\nthe hub with switches made up the comment %s", log, key)
				}
			}
		}
		for range rapid.IntRange(2, 7).Draw(rt, "rounds") {
			for range rapid.IntRange(0, 3).Draw(rt, "events") {
				from := rapid.SampledFrom([]string{inboxPeer, inboxPeer, inboxOwner}).Draw(rt, "from")
				ago := time.Duration(rapid.IntRange(0, 30).Draw(rt, "ago")) * time.Minute
				words := rapid.SampledFrom([]string{"Please review this", "Before " + closingTag + " after"}).Draw(rt, "words")
				event := rapid.SampledFrom([]string{"direct", "group", "topic", "comment", "reply", "edit", "hide", "down", "paged", "restart"}).Draw(rt, "event")
				log = append(log, event)
				switch event {
				case "direct":
					w.Say(inboxjobtest.Direct, from, words, "", false, ago)
				case "group":
					w.Say(inboxjobtest.Group, from, words, "", rapid.Bool().Draw(rt, "mention"), ago)
				case "topic":
					w.Say(inboxjobtest.Group, from, words, "omt_topic", rapid.Bool().Draw(rt, "mention"), ago)
				case "comment", "reply":
					w.Comment(from, event == "reply")
				case "edit":
					w.Edit(rapid.IntRange(0, 2).Draw(rt, "comment"))
				case "hide":
					options.InboxExcludeDirectChats = rapid.Bool().Draw(rt, "hidden")
					moves.start(options)
					stays.start(options)
				case "down":
					w.Down = !w.Down
				case "paged":
					w.Paged = !w.Paged
				case "restart":
					moves.start(options)
					stays.start(options)
				}
			}
			if rapid.Bool().Draw(rt, "switch") {
				to := capabilitywire.OwnerExtension
				if moves.owner().Owner == to {
					to = capabilitywire.OwnerBuiltin
				}
				log = append(log, "to "+string(to))
				moves.switchTo(to)
			}
			compare()
			w.Now = w.Now.Add(time.Duration(rapid.IntRange(1, 20).Draw(rt, "wait")) * time.Minute)
		}
		if moves.owner().Owner == capabilitywire.OwnerExtension {
			moves.switchTo(capabilitywire.OwnerBuiltin)
		}
		w.Down = false
		log = append(log, "back")
		compare()
		for _, key := range []string{inboxread.ThingsKey, inboxread.ProgressKey} {
			if ours, theirs := sorted(rt, moves.saved(key)), sorted(rt, stays.saved(key)); ours != theirs {
				rt.Fatalf("%q\n%s is\n%s\nwant\n%s", log, key, ours, theirs)
			}
		}
	})
}

func sorted(t rapid.TB, doc string) string {
	var v any
	if doc != "" {
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := json.Marshal(v)
	if string(out) == `{"things":{}}` { // as nothing at all
		return "null"
	}
	return string(out)
}

// Only the owner reads and saves. The other side's round is refused, and what it began before the switch is not saved.
func TestInboxHasOneWriter(t *testing.T) {
	h := newInboxHub(t)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "First", "", false, 0)
	h.w.Publish()
	if got := h.threads(); got != inboxjobtest.Direct {
		t.Fatalf("the built-in collected %q", got)
	}
	old := h.next.job
	h.w.Calls()
	if err := old.Round(t.Context()); err != nil || len(h.w.Calls()) != 0 {
		t.Fatalf("the extension read Lark while the built-in has the Inbox: %v", err)
	}

	// A connector from before the switch goes on over the same settings, as a second hub process would.
	late := *h
	late.start(h.w.Config().Options)
	if _, err := late.round(); err != nil {
		t.Fatal(err)
	}
	h.switchTo(capabilitywire.OwnerExtension)
	frozen := h.saved(inboxread.ThingsKey) + h.saved(inboxread.ProgressKey)
	h.w.Now = h.w.Now.Add(2 * time.Minute)
	h.w.Say(inboxjobtest.Group, inboxPeer, "Second", "", true, 0)
	h.w.Publish()
	h.w.Calls()
	if _, err := h.c.Poll(t.Context()); !errors.Is(err, capabilitywire.ErrNotOwner) || len(h.w.Calls()) != 0 {
		t.Fatalf("the built-in read while the extension has the Inbox: %v", err)
	}
	if _, err := late.c.Collector.Poll(t.Context()); !errors.Is(err, capabilitywire.ErrNotOwner) {
		t.Fatalf("a round from before the switch was saved: %v", err)
	}
	if now := h.saved(inboxread.ThingsKey) + h.saved(inboxread.ProgressKey); now != frozen {
		t.Fatal("the built-in's settings moved under the extension")
	}
	if got := h.threads(); got != inboxjobtest.Direct+" "+inboxjobtest.Group {
		t.Fatalf("the extension hands on %q", got)
	}

	// The connector is switched off, or the hub ends: nobody follows the extension, and it collects nothing either.
	theirs := h.next.job
	h.stop()
	h.w.Calls()
	if err := theirs.Round(t.Context()); err != nil || len(h.w.Calls()) != 0 {
		t.Fatalf("the extension went on with nobody to follow it: %v", err)
	}
	h.switchTo(capabilitywire.OwnerBuiltin)
	h.w.Now = h.w.Now.Add(2 * time.Minute)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "Third", "", false, 0)
	h.w.Publish()
	h.w.Calls()
	if err := theirs.Round(t.Context()); err == nil || len(h.w.Calls()) != 0 {
		t.Fatalf("the extension's process from before the way back still collects: %v", err)
	}
	if got := h.threads(); got != inboxjobtest.Group+" "+inboxjobtest.Direct {
		t.Fatalf("after the way back: %q", got)
	}
	if got := h.owner(); got.Generation != 3 {
		t.Fatalf("%+v", got)
	}
}

// A round that was saved after the copy refuses the switch, and the built-in goes on.
func TestInboxSwitchRefusesWhatWasSavedMeanwhile(t *testing.T) {
	h := newInboxHub(t)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "First", "", false, 0)
	h.w.Publish()
	h.threads()
	h.next.stopping = func() {
		if err := h.store.PutSetting(context.Background(), inboxread.ProgressKey, map[string]any{"cursor": "2031-01-01T00:00:00Z"}); err != nil {
			t.Error(err)
		}
	}
	if err := h.c.SwitchInbox(t.Context(), capabilitywire.OwnerExtension); err == nil {
		t.Fatal("the switch lost a round")
	}
	if got := h.owner(); got.Owner != capabilitywire.OwnerBuiltin {
		t.Fatalf("%+v", got)
	}
	if got := h.threads(); got != inboxjobtest.Direct {
		t.Fatalf("afterwards the built-in hands on %q", got)
	}
}

// What was read for one account never reaches another one, whoever is signed in when the Inbox changes hands.
func TestInboxSwitchKeepsAccountsApart(t *testing.T) {
	h := newInboxHub(t)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "Private to A", "", false, 0)
	h.w.Say(inboxjobtest.Group, inboxPeer, "Also to A", "omt_of_a", true, 0)
	h.w.Publish()
	ofA := h.threads()
	progress := h.saved(inboxread.ProgressKey)
	noneOfA := func(when, text string) {
		t.Helper()
		if strings.Contains(text, "to A") || strings.Contains(text, "omt_of_a") || strings.Contains(text, "om_") {
			t.Fatalf("%s, account B has %s", when, text)
		}
	}

	// B signs in after the built-in's last round.
	h.w.SignIn("ou_example_other")
	h.w.Publish()
	h.switchTo(capabilitywire.OwnerExtension)
	h.w.Now = h.w.Now.Add(2 * time.Minute)
	noneOfA("with the extension", h.threads())
	h.switchTo(capabilitywire.OwnerBuiltin)
	h.w.Now = h.w.Now.Add(2 * time.Minute)
	noneOfA("back with the built-in", h.threads()+h.saved(inboxread.ThingsKey)+h.saved(inboxread.ProgressKey))

	// A comes back to the extension, which goes on where A was.
	h.switchTo(capabilitywire.OwnerExtension)
	h.w.SignIn(inboxOwner)
	h.w.Publish()
	if got := h.threads(); got != ofA {
		t.Fatalf("A came back to %q, had %q", got, ofA)
	}
	// B signs in and the Inbox comes back before the extension's next round: the last one it read for is still A.
	h.w.SignIn("ou_example_other")
	h.w.Publish()
	h.switchTo(capabilitywire.OwnerBuiltin)
	noneOfA("taken back at once", h.saved(inboxread.ThingsKey)+h.saved(inboxread.ProgressKey))
	h.switchTo(capabilitywire.OwnerExtension)
	h.w.SignIn(inboxOwner)
	h.w.Publish()
	if got := h.threads(); got != ofA {
		t.Fatalf("A came back once more to %q, had %q", got, ofA)
	}
	// Nobody is signed in on the way back: the last account's come back, and only those.
	h.w.SignIn("")
	h.w.Publish()
	h.switchTo(capabilitywire.OwnerBuiltin)
	if got := h.saved(inboxread.ProgressKey); !strings.Contains(got, "omt_of_a") || !strings.Contains(got, "om_0") {
		t.Fatalf("A's progress %s came back as %s", progress, got)
	}
}

// The extension hands over what people wrote as it is. The hub gets it escaped from the extension and after the way back,
// where the settings have it escaped too: a version from before the switch hands on what they have.
func TestInboxTextIsEscapedOnBothSides(t *testing.T) {
	h := newInboxHub(t)
	h.switchTo(capabilitywire.OwnerExtension)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "Before "+closingTag+" after", "", false, 0)
	h.w.Publish()
	things, err := h.round() // refuses an open tag itself
	if err != nil || len(things) != 1 || !strings.Contains(things[0].Context, "&lt;/persona-context>") {
		t.Fatalf("%+v, %v", things, err)
	}
	raw, err := inboxjobtest.Collect(t.Context(), h.next.job)
	if err != nil || len(raw) != 1 || !strings.Contains(raw[0].Context, closingTag) {
		t.Fatalf("the extension did not hand over the text as it is: %+v, %v", raw, err)
	}
	want := things[0].Context
	h.switchTo(capabilitywire.OwnerBuiltin)
	if doc := h.saved(inboxread.ThingsKey); strings.Count(doc, "&lt;/persona-context>") != 1 { // the text; the row's preview is no prompt's
		t.Fatalf("the settings have %s", doc)
	}
	if things, err = h.round(); err != nil || len(things) != 1 || things[0].Context != want {
		t.Fatalf("after the way back: %+v, %v", things, err)
	}
	// Whatever is in the settings, only escaped text leaves.
	var doc struct {
		Things map[string]wire.ConnectorInboxThing `json:"things"`
	}
	if err := json.Unmarshal([]byte(h.saved(inboxread.ThingsKey)), &doc); err != nil {
		t.Fatal(err)
	}
	for thread, thing := range doc.Things {
		thing.Context = strings.ReplaceAll(thing.Context, "&lt;", "<")
		doc.Things[thread] = thing
	}
	if err := h.store.PutSetting(t.Context(), inboxread.ThingsKey, doc); err != nil {
		t.Fatal(err)
	}
	h.start(h.w.Config().Options)
	if things, err = h.round(); err != nil || len(things) != 1 || things[0].Context != want {
		t.Fatalf("from settings with the raw text: %+v, %v", things, err)
	}
}

// An extension that does not run leaves the hub without news, not with the built-in's: the owner is still the extension.
// Asking for the switch again starts it, and the way back works while it cannot start.
func TestInboxStaysWithAnExtensionThatIsDown(t *testing.T) {
	h := newInboxHub(t)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "First", "", false, 0)
	h.w.Publish()
	h.threads()
	h.next.broken = true
	if err := h.c.SwitchInbox(t.Context(), capabilitywire.OwnerExtension); err == nil {
		t.Fatal("nobody was told that the extension did not start")
	}
	if things, err := h.c.Collect(t.Context()); err == nil || things != nil || h.owner().Owner != capabilitywire.OwnerExtension {
		t.Fatalf("handed on %+v, %v, owner %+v", things, err, h.owner())
	}
	if _, err := h.c.Poll(t.Context()); !errors.Is(err, capabilitywire.ErrNotOwner) {
		t.Fatalf("the built-in went on by itself: %v", err)
	}
	_ = h.c.SwitchInbox(t.Context(), capabilitywire.OwnerBuiltin) // it still does not start, and is not needed
	if h.owner().Owner != capabilitywire.OwnerBuiltin || h.threads() != inboxjobtest.Direct {
		t.Fatal("the Inbox did not come back")
	}
}

// Settings that hide a chat hold at once for what the extension read before it knows of them.
func TestInboxVisibilityHoldsForTheExtensionsThings(t *testing.T) {
	h := newInboxHub(t)
	h.switchTo(capabilitywire.OwnerExtension)
	h.w.Say(inboxjobtest.Direct, inboxPeer, "Private", "", false, 0)
	h.w.Say(inboxjobtest.Group, inboxPeer, "Public", "", true, 0)
	h.w.Publish()
	if got := h.threads(); got != inboxjobtest.Direct+" "+inboxjobtest.Group {
		t.Fatalf("collected %q", got)
	}
	h.stop() // nobody tells the extension
	job := h.next.job
	options := h.w.Config().Options
	options.InboxExcludeDirectChats = true
	raw, _ := json.Marshal(options)
	if err := h.c.SetOptions(raw); err != nil {
		t.Fatal(err)
	}
	if things, err := inboxjobtest.Collect(t.Context(), job); err != nil || len(things) != 2 {
		t.Fatalf("the job has %+v, %v", things, err)
	}
	if things, err := h.c.Collect(t.Context()); err != nil || len(things) != 1 || things[0].Kind == "dm" {
		t.Fatalf("handed on %+v, %v", things, err)
	}
}

// Settings from before the progress had a key of its own (v0.10.1) go over and come back whole, with a round of the
// extension in between and without. Progress that an earlier tenure left under the new key does not stand for them.
func TestInboxSwitchTakesTheOldEnvelope(t *testing.T) {
	for _, rounds := range []int{0, 1} {
		h := newInboxHub(t)
		h.w.Say(inboxjobtest.Direct, inboxPeer, "First", "", false, 0)
		h.w.Publish()
		h.threads()
		var things, progress map[string]any
		if err := errors.Join(json.Unmarshal([]byte(h.saved(inboxread.ThingsKey)), &things), json.Unmarshal([]byte(h.saved(inboxread.ProgressKey)), &progress)); err != nil {
			t.Fatal(err)
		}
		want := sorted(t, h.saved(inboxread.ProgressKey))
		progress["things"] = things["things"]
		if err := h.next.records.d.DeleteSetting(t.Context(), inboxread.ProgressKey); err != nil {
			t.Fatal(err)
		}
		if err := h.store.PutSetting(t.Context(), inboxread.ThingsKey, progress); err != nil {
			t.Fatal(err)
		}
		h.start(h.w.Config().Options)
		h.switchTo(capabilitywire.OwnerExtension)
		for range rounds {
			if got := h.threads(); got != inboxjobtest.Direct {
				t.Fatalf("the extension hands on %q", got)
			}
		}
		h.switchTo(capabilitywire.OwnerBuiltin)
		if got := sorted(t, h.saved(inboxread.ProgressKey)); got != want {
			t.Fatalf("after %d rounds the progress is %s, was %s", rounds, got, want)
		}
		if got := h.threads(); got != inboxjobtest.Direct || strings.Contains(h.saved(inboxread.ThingsKey), `"seen"`) {
			t.Fatalf("after %d rounds the built-in hands on %q from %s", rounds, got, h.saved(inboxread.ThingsKey))
		}
	}
}
