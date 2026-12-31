//go:build !persona_without_task_workspace && !persona_without_lark && !persona_core_only

package all

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	larkext "github.com/nwverse/persona/server/extensions/lark"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob"
	"github.com/nwverse/persona/server/extensions/lark/inboxjob/inboxjobtest"
	"github.com/nwverse/persona/server/extensions/lark/inboxread"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/capabilitywire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/lark"
	"github.com/nwverse/persona/server/internal/larksyncwire"
)

// These tests run a manager as a process of its own, with the candidate extension's real program under it, and end the
// manager with SIGKILL in the middle of a switch. Only Lark and the assistant are made up.

func init() {
	testPrograms["lark-inbox-hub"] = runInboxHub
	testPrograms["lark-candidate"] = func() { _ = larkext.Run(context.Background(), "test") }
}

// said is a line of the manager's process.
type said struct {
	Event  string            `json:"event"` // started, at, inbox, switched, enabled
	Point  string            `json:"point,omitempty"`
	Error  string            `json:"error,omitempty"`
	Things map[string]string `json:"things,omitempty"` // thread -> context, as the assistant is given them
	Failed string            `json:"failed,omitempty"` // the read's error
	Names  []string          `json:"names,omitempty"`  // every source the hub has
}

// pausingStore stops the process where the test wants to end it.
type pausingStore struct {
	*db.DB
	say func(said)
}

func (s *pausingStore) pause(point string) {
	if os.Getenv("LARK_INBOX_PAUSE") == point {
		s.say(said{Event: "at", Point: point})
		select {}
	}
}

func (s *pausingStore) ChangeCapabilityOwnerWithSettings(ctx context.Context, capability string, held capabilitywire.Tenure, to capabilitywire.Owner, id capabilitywire.SuccessorID, keys []string,
	change func(map[string]json.RawMessage) (map[string]any, error)) (capabilitywire.Tenure, error) {
	s.pause("copied")
	inside := false
	next, err := s.DB.ChangeCapabilityOwnerWithSettings(ctx, capability, held, to, id, keys, func(now map[string]json.RawMessage) (map[string]any, error) {
		inside = true
		values, err := change(now)
		s.pause("in the transaction") // the owner's row is written, and nothing committed
		return values, err
	})
	if inside && err == nil {
		s.pause("saved")
	}
	return next, err
}

// runInboxHub is the manager's process. It obeys the lines on its input: "switch <owner>", "enable", "disable",
// "preview <directory>".
func runInboxHub() {
	fail := func(what string, err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, what, err)
			os.Exit(1)
		}
	}
	var mu sync.Mutex
	out := json.NewEncoder(os.Stdout)
	say := func(s said) { mu.Lock(); defer mu.Unlock(); _ = out.Encode(s) }
	ctx := context.Background()
	d, err := db.Open(ctx, os.Getenv("LARK_INBOX_DB"), db.ManagerSet)
	fail("open", err)
	lease, err := d.AcquireManagerWriterLease(ctx, "lark-inbox-hub", 5*time.Minute)
	fail("lease", err)
	d.SetWriterLease(lease)
	config := &extmgr.Config{Listen: ":18660", Token: "synthetic", PublicURL: "http://hub.example:18660"}
	config.Lark.CLI, config.Lark.Prefer = &lark.CLIConfig{Bin: os.Getenv("LARK_INBOX_CLI"), Profile: "example"}, "cli"
	m := extmgr.New(extmgr.Options{Dir: filepath.Join(os.Getenv("LARK_INBOX_DIR"), "home"), Store: &pausingStore{d, say}, Lang: func() i18n.Lang { return i18n.En }, Config: config,
		Logf: func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) },
		Assistant: func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
			if method != assistantwire.MethodInboxCollected {
				return json.RawMessage(`{}`), nil // also: no model sorts new items
			}
			var round assistantwire.InboxRound
			_ = json.Unmarshal(params, &round)
			for _, src := range round.Sources {
				if src.ID != "larkcli" {
					continue
				}
				things := map[string]string{}
				for _, thing := range src.Things {
					things[thing.Thread+" "+thing.Last] = thing.Context
				}
				say(said{Event: "inbox", Things: things, Failed: src.ReadError, Names: slices.Sorted(maps.Keys(round.Names))})
			}
			return json.RawMessage(`{}`), nil
		}})
	go func() { fail("run", m.Run(ctx)) }()
	<-m.Started()
	hello, _ := json.Marshal(assistantwire.Hello{})
	m.Hello(hello)
	do := func(method, path, body string) error {
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		for _, h := range []string{extwire.HeaderOwner, extwire.HeaderAdmin} {
			r.Header.Set(h, "1")
		}
		r.Header.Set(extwire.HeaderRole, "full")
		w := httptest.NewRecorder()
		if m.ServeHTTP(w, r); w.Code != http.StatusOK {
			return fmt.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		return nil
	}
	if os.Getenv("LARK_INBOX_FIRST") != "" {
		fail("secret", do("PUT", "/api/v1/extensions/"+os.Getenv("LARK_INBOX_ID")+"/-/secrets/app_secret", `{"value":"synthetic"}`))
	}
	say(said{Event: "started"})
	text := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		what, to, _ := strings.Cut(lines.Text(), " ")
		switch what {
		case "switch":
			say(said{Event: "switched", Error: text(m.SwitchInbox(ctx, capabilitywire.Owner(to)))})
		case "preview":
			say(said{Event: "previewed", Error: text(do("POST", "/api/v1/extensions/-/preview", fmt.Sprintf(`{"source":%q}`, "dir:"+to)))})
		case "preview-up":
			say(said{Event: "previewed", Error: text(do("POST", "/api/v1/extensions/-/preview", fmt.Sprintf(`{"source":%q,"upgrade":"lark"}`, "dir:"+to)))})
		case "enable", "disable":
			say(said{Event: "enabled", Error: text(do("PUT", "/api/v1/extensions/"+os.Getenv("LARK_INBOX_ID")+"/-/enabled", fmt.Sprintf(`{"enabled":%v}`, what == "enable")))})
		case "connector":
			on := to == "on" || to == "true"
			say(said{Event: "connector", Error: text(do("PUT", "/api/v1/connectors/larkcli/settings", fmt.Sprintf(`{"enabled":%v}`, on)))})
		}
	}
	os.Exit(0) // the test is over
}

// inboxDrill is a hub's database, home and account, and the process that runs them now.
type inboxDrill struct {
	t    *testing.T
	w    *inboxjobtest.World
	d    *db.DB
	url  string
	dir  string
	row  extension.Record
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  chan said
	logs strings.Builder
	mu   sync.Mutex
	have map[string]string // every thing the assistant was ever given
	id   string            // the extension that enable and disable are about
}

func newInboxDrill(t *testing.T) *inboxDrill {
	t.Helper()
	base := os.Getenv(dbtest.Env)
	if base == "" {
		t.Skip(dbtest.Env + " not set")
	}
	url, drop, err := dbtest.Own(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	return openInboxDrill(t, url, func(*inboxjobtest.World) {})
}

// openInboxDrill opens the database at url after before, which may have another version make it.
func openInboxDrill(t *testing.T, url string, before func(*inboxjobtest.World)) *inboxDrill {
	t.Helper()
	dir, err := os.MkdirTemp("", "li-") // short: sockets live under it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	lark := filepath.Join(dir, "lark")
	if err := os.Mkdir(lark, 0o700); err != nil {
		t.Fatal(err)
	}
	w := inboxjobtest.NewWorld(t, lark)
	w.Now = time.Now().UTC().Truncate(time.Second)
	before(w)
	d, err := db.Open(t.Context(), url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	h := &inboxDrill{t: t, d: d, url: url, dir: dir, w: w, have: map[string]string{}, id: "lark"}
	h.install(larkext.Manifest, true)
	if err := d.PutSetting(t.Context(), "extension_sandbox", json.RawMessage(`{"seeded":true,"on":{"lark":false}}`)); err != nil { // the program is this test binary
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			h.mu.Lock()
			defer h.mu.Unlock()
			t.Logf("the managers logged\n%s", h.logs.String())
		}
	})
	return h
}

// install has the candidate's package installed as the manifest says: from the official market with its signature, or from a
// directory.
func (h *inboxDrill) install(manifest []byte, official bool) {
	h.t.Helper()
	self, err1 := os.Executable()
	spec, err2 := extension.ParseMarket(extension.Official.Spec)
	m, err3 := extension.Parse(manifest)
	if err := errors.Join(err1, err2, err3); err != nil {
		h.t.Fatal(err)
	}
	now := time.Now().UTC()
	h.row = extension.Record{ID: m.ID, Source: extension.SourceInstalled, Origin: "dir:/example", Version: m.Version, Manifest: manifest, Granted: m.Permissions,
		GrantedDigest: extension.Digest(m), Config: json.RawMessage(`{"app_id":"cli_example"}`), Enabled: true, InstalledAt: now, UpdatedAt: now}
	if official {
		h.row.Origin, h.row.MarketKey = extension.MarketOrigin(extension.MarketID(spec), m.ID), extension.Official.SigningKey
	}
	h.pack(filepath.Join(h.dir, "home", "extensions", "installed", h.row.StorageKey(), h.row.Version), manifest, self)
	if err := h.d.PutExtension(h.t.Context(), h.row); err != nil {
		h.t.Fatal(err)
	}
}

// pack writes a package whose program is this test binary as the candidate.
func (h *inboxDrill) pack(dir string, manifest []byte, self string) {
	h.t.Helper()
	for name, body := range map[string]string{extension.ManifestFile: string(manifest), "bin/lark-" + runtime.GOOS + "-" + runtime.GOARCH: "#!/bin/sh\nexec " + self + " lark-candidate\n"} {
		path := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(body), 0o755)); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *inboxDrill) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logs.Write(p)
}

// start runs the manager, which stops for good at pause.
func (h *inboxDrill) start(pause string) {
	h.t.Helper()
	self, _ := os.Executable()
	h.cmd = exec.Command(self, "lark-inbox-hub")
	h.cmd.Env = append(os.Environ(), "LARK_INBOX_DB="+h.url, "LARK_INBOX_DIR="+h.dir, "LARK_INBOX_CLI="+h.w.CLI, "LARK_INBOX_PAUSE="+pause, "LARK_INBOX_ID="+h.id)
	if h.out == nil {
		h.cmd.Env = append(h.cmd.Env, "LARK_INBOX_FIRST=1")
	}
	h.cmd.Stderr = h
	in, err1 := h.cmd.StdinPipe()
	stdout, err2 := h.cmd.StdoutPipe()
	if err1 != nil || err2 != nil {
		h.t.Fatal(err1, err2)
	}
	if err := h.cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	out := make(chan said, 1024)
	go func() {
		defer close(out)
		for lines := json.NewDecoder(stdout); ; {
			var s said
			if lines.Decode(&s) != nil {
				return
			}
			out <- s
		}
	}()
	h.in, h.out = in, out
	cmd := h.cmd
	h.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	h.until("started", func(s said) bool { return s.Event == "started" })
}

// kill ends the manager with SIGKILL. Its extension's program ends with it, as its input does.
func (h *inboxDrill) kill() {
	h.t.Helper()
	if err := h.cmd.Process.Kill(); err != nil {
		h.t.Fatal(err)
	}
	_ = h.cmd.Wait()
	for range h.out { // what it still said
	}
}

func (h *inboxDrill) tell(line string) {
	h.t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		h.t.Fatal(err)
	}
}

// until takes what the manager says up to the line that ok wants, and checks every handover to the assistant.
func (h *inboxDrill) until(what string, ok func(said) bool) said {
	h.t.Helper()
	limit := time.After(60 * time.Second)
	for {
		select {
		case s, open := <-h.out:
			if !open {
				h.t.Fatalf("the manager ended before %s", what)
			}
			line, _ := json.Marshal(s)
			_, _ = fmt.Fprintf(h, "said %s\n", line)
			for key, context := range s.Things {
				if strings.Contains(context, closingTag) {
					h.t.Fatalf("%s was handed over with a tag that closes the hub's block", key)
				}
				if had, seen := h.have[key]; seen && had != context {
					h.t.Fatalf("%s changed its words:\n%s\nnow\n%s", key, had, context)
				}
				h.have[key] = context
			}
			if slices.Contains(s.Names, inboxjob.ConnectorID) {
				h.t.Fatalf("the hub has the extension's connector as a source of its own: %q", s.Names)
			}
			if ok(s) {
				return s
			}
		case <-limit:
			h.t.Fatalf("waited in vain for %s", what)
		}
	}
}

// say adds a message to the account and answers what the assistant is to be given for it.
func (h *inboxDrill) say(text string) string {
	h.w.Now = time.Now().UTC().Truncate(time.Second)
	topic := fmt.Sprintf("omt_%d", h.w.Said())
	h.w.Say(inboxjobtest.Group, inboxPeer, text+" "+closingTag, topic, true, 0)
	h.w.Publish()
	return "larkcli:chat:" + inboxjobtest.Group + ":thread:" + topic + " "
}

func (h *inboxDrill) given(thread string) {
	h.t.Helper()
	h.until(thread, func(s said) bool {
		for key := range s.Things {
			if strings.HasPrefix(key, thread) {
				return true
			}
		}
		return false
	})
}

func (h *inboxDrill) switchTo(to capabilitywire.Owner) {
	h.t.Helper()
	h.tell("switch " + string(to))
	if s := h.until("the switch", func(s said) bool { return s.Event == "switched" }); s.Error != "" {
		h.t.Fatalf("to %s: %s", to, s.Error)
	}
}

func (h *inboxDrill) connector(on bool) {
	h.t.Helper()
	h.tell(fmt.Sprintf("connector %v", on))
	if s := h.until("the connector switch", func(s said) bool { return s.Event == "connector" }); s.Error != "" {
		h.t.Fatalf("connector on=%v: %s", on, s.Error)
	}
}

func (h *inboxDrill) extension(on bool) {
	h.t.Helper()
	what := "disable"
	if on {
		what = "enable"
	}
	h.tell(what)
	if s := h.until("the extension switch", func(s said) bool { return s.Event == "enabled" }); s.Error != "" {
		h.t.Fatalf("extension on=%v: %s", on, s.Error)
	}
}

// kept is what each side has saved: the settings and the extension's records.
type kept struct {
	owner              capabilitywire.Tenure
	settings, progress string
	config             bool   // the extension may collect
	records            string // what it kept
}

func (h *inboxDrill) kept() (out kept) {
	h.t.Helper()
	ctx := context.Background()
	var err error
	if out.owner, err = h.d.CapabilityTenure(ctx, larksyncwire.CapabilityInbox); err != nil {
		h.t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, h.url) // past this process's own cache of the settings
	if err != nil {
		h.t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := conn.QueryRow(ctx, `SELECT coalesce((SELECT value::text FROM settings WHERE key = $1), ''), coalesce((SELECT value::text FROM settings WHERE key = $2), ''),
		EXISTS (SELECT 1 FROM extension_records WHERE collection = 'inbox' AND record_key = 'config'),
		coalesce((SELECT string_agg(record_key || ' ' || convert_from(value_bytes, 'UTF8'), E'\n' ORDER BY record_key) FROM extension_records WHERE collection = 'inbox' AND record_key <> 'config'), '')`,
		inboxread.ThingsKey, inboxread.ProgressKey).Scan(&out.settings, &out.progress, &out.config, &out.records); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// Each step of the switch in both directions, with the manager killed in it. The next manager runs whichever side the
// database names, and only that one; asking again finishes the switch, and nothing is lost, repeated or given another word.
func TestInboxSwitchSurvivesKills(t *testing.T) {
	builtin, ext := capabilitywire.OwnerBuiltin, capabilitywire.OwnerExtension
	for _, to := range []capabilitywire.Owner{ext, builtin} {
		for _, point := range []string{"copied", "in the transaction", "saved"} {
			t.Run(fmt.Sprintf("to %s, %s", to, point), func(t *testing.T) {
				h := newInboxDrill(t)
				from := map[capabilitywire.Owner]capabilitywire.Owner{ext: builtin, builtin: ext}[to]
				first := h.say("First")
				h.start("")
				h.given(first)
				if from == ext {
					second := h.say("Before the way back")
					h.switchTo(ext)
					h.given(second)
				}
				h.kill() // the next one stops at point
				h.start(point)
				before := h.kept()
				h.tell("switch " + string(to))
				h.until(point, func(s said) bool { return s.Event == "at" })
				h.kill()

				after := h.kept()
				want := from
				if point == "saved" {
					want = to
				}
				if after.owner.Owner != want || point != "saved" && after.owner != before.owner {
					t.Fatalf("the owner is %+v, was %+v", after.owner, before.owner)
				}
				if after.config {
					t.Fatal("the extension may still collect while the Inbox changes hands")
				}
				if want == from && from == builtin && (after.settings != before.settings || after.progress != before.progress) {
					t.Fatal("the built-in's settings changed without the owner")
				}

				meanwhile := h.say("While nobody ran")
				h.start("")
				h.given(meanwhile)
				h.oneWriter(want)
				last := h.say("Afterwards") // before a round that comes at once: the next one is minutes away
				h.switchTo(to)
				if want == to {
					h.kill()
					h.start("")
				}
				h.given(last)
				h.oneWriter(to)
				h.complete(first, meanwhile, last)
			})
		}
	}
}

// oneWriter has the side that is not the owner keep what it had while the owner takes in a message.
func (h *inboxDrill) oneWriter(owner capabilitywire.Owner) {
	h.t.Helper()
	k := h.kept()
	if k.owner.Owner != owner || k.config != (owner == capabilitywire.OwnerExtension) {
		h.t.Fatalf("the owner is %+v, the extension may collect: %v", k.owner, k.config)
	}
	mine, theirs := k.settings+k.progress, k.records
	if owner == capabilitywire.OwnerExtension {
		mine, theirs = theirs, mine
	}
	newest := fmt.Sprintf(`"om_%d"`, h.w.Said()-1)
	if !strings.Contains(mine, newest) || strings.Contains(theirs, newest) {
		h.t.Fatalf("message %s: the owner has it %v, the other side %v", newest, strings.Contains(mine, newest), strings.Contains(theirs, newest))
	}
}

// complete has every thread given to the assistant once: under one last message and with one text.
func (h *inboxDrill) complete(threads ...string) {
	h.t.Helper()
	for _, thread := range threads {
		n := 0
		for key := range h.have {
			if strings.HasPrefix(key, thread) {
				n++
			}
		}
		if n != 1 {
			h.t.Fatalf("%s was given %d times: %q", thread, n, slices.Sorted(maps.Keys(h.have)))
		}
	}
	if len(h.have) != h.w.Said() {
		h.t.Fatalf("%d messages became %d things: %q", h.w.Said(), len(h.have), slices.Sorted(maps.Keys(h.have)))
	}
}

// The extension starts to collect as soon as it is admitted: a program that has just started waits 30 seconds for its first
// round, and one that looks for settings a minute. It is switched on without a sorting model, as it only feeds the hub's own
// connector, whose items are sorted as before.
func TestInboxSwitchWakesTheExtension(t *testing.T) {
	h := newInboxDrill(t)
	first := h.say("First")
	h.start("")
	h.given(first)
	for _, line := range []string{"disable", "enable"} {
		h.tell(line)
		if s := h.until(line, func(s said) bool { return s.Event == "enabled" }); s.Error != "" {
			t.Fatalf("%s: %s", line, s.Error)
		}
	}
	for range 2 {
		thread := h.say("As the Inbox moves")
		h.tell("switch extension")
		began := time.Now()
		h.given(thread)
		if took := time.Since(began); took > 20*time.Second {
			t.Fatalf("the extension's first round came after %s", took)
		}
		h.oneWriter(capabilitywire.OwnerExtension)
		thread = h.say("Back")
		h.switchTo(capabilitywire.OwnerBuiltin)
		h.given(thread)
	}
}

// The extension's storage permission does not let the host bind a new run while the package is disabled. The way back
// therefore refuses before changing the owner or the built-in's settings; enabling it makes the same way back succeed.
func TestInboxWayBackNeedsTheExtensionEnabled(t *testing.T) {
	h := newInboxDrill(t)
	first := h.say("First")
	h.start("")
	h.given(first)
	second := h.say("With the extension")
	h.switchTo(capabilitywire.OwnerExtension)
	h.given(second)
	before := h.kept()

	h.extension(false)
	h.tell("switch builtin")
	s := h.until("the refused way back", func(s said) bool { return s.Event == "switched" })
	if s.Error == "" {
		t.Fatal("the Inbox came back from a disabled extension")
	}
	after := h.kept()
	if after.owner != before.owner || after.settings != before.settings || after.progress != before.progress {
		t.Fatalf("the refused way back changed owner or settings: before %+v after %+v", before, after)
	}

	h.extension(true)
	h.switchTo(capabilitywire.OwnerBuiltin)
	back := h.kept()
	if back.owner.Owner != capabilitywire.OwnerBuiltin || back.config || !strings.Contains(back.settings+back.progress, `"om_1"`) {
		t.Fatalf("the enabled way back did not bring the extension's last progress: %+v", back)
	}
}

// A config record left behind is not permission for a new extension process to collect. After the plugin and the hub
// connector both stopped, a new process started for the extension's other abilities waits for this host run's
// inbox.collect; only enabling the hub connector asks it and collection resumes.
func TestAnUnwokenExtensionProcessDoesNotCollect(t *testing.T) {
	h := newInboxDrill(t)
	// Another ordinary connector keeps the restarted process alive, as the extension's other abilities do. It has no
	// Inbox and does not change the feeder admission shape.
	var manifest map[string]any
	if err := json.Unmarshal(larkext.Manifest, &manifest); err != nil {
		t.Fatal(err)
	}
	contributes := manifest["contributes"].(map[string]any)
	connectors := contributes["connectors"].([]any)
	contributes["connectors"] = append(connectors, map[string]any{
		"id": "larkkeepalive", "name": "Other ability", "capabilities": []string{"status"},
	})
	raw, _ := json.Marshal(manifest)
	h.install(raw, true)
	first := h.say("First")
	h.start("")
	h.given(first)
	second := h.say("With the extension")
	h.switchTo(capabilitywire.OwnerExtension)
	h.given(second)

	h.extension(false) // the feeder goes away; guide leaves the config but cannot be woken
	// Let the follow loop replace the guide: the new one never admitted the old revision, so stopping the hub connector
	// later cannot dismiss that config on its behalf.
	time.Sleep(3 * time.Second) // sleep-ok: let the real follow loop replace its guide before stopping the hub connector
	h.connector(false)          // the hub's Watch stops without dismissing a revision it no longer remembers
	if !h.kept().config {
		t.Fatal("the old config was dismissed before the new process started; this is not the reported chain")
	}
	third := h.say("While the hub connector is off")
	h.w.Calls()

	before := h.cmd.Process.Pid
	h.extension(true)
	// The owner already is the extension. Asking for that same owner only starts its program (as another ability's
	// restart would); it neither hands anything over nor calls inbox.collect.
	h.switchTo(capabilitywire.OwnerExtension)
	if h.cmd.Process.Pid != before {
		t.Fatal("the manager changed")
	}
	time.Sleep(45 * time.Second) // sleep-ok: observe the real restarted process past its 30s first-round timer for any CLI read
	var reads []string
	for _, call := range h.w.Calls() {
		if !strings.Contains(call, "--version") { // startup's supported-version probe is not a collection
			reads = append(reads, call)
		}
	}
	if len(reads) != 0 {
		t.Fatalf("the unwoken process collected: %q", reads)
	}
	if records := h.kept().records; strings.Contains(records, fmt.Sprintf(`"om_%d"`, h.w.Said()-1)) {
		t.Fatalf("the unwoken process saved the new message: %s", records)
	}

	h.connector(true)
	h.given(third)
	h.oneWriter(capabilitywire.OwnerExtension)
}

// Attaching an installed official package leaves its market origin and signature on the row, but the program reached on
// those sockets is not the verified local package. After a reload it keeps the ordinary Inbox rules, cannot become the
// successor, and cannot be upgraded in place; detaching is required first.
func TestAnAttachedOfficialPackageKeepsTheInboxRules(t *testing.T) {
	h := newInboxDrill(t)
	h.row.Enabled = false
	h.row.Remote = &extension.Remote{RPCSocket: filepath.Join(h.dir, "attached-lark.sock"), Package: true}
	if err := h.d.PutExtension(t.Context(), h.row); err != nil {
		t.Fatal(err)
	}
	h.start("") // reloads the installed row with Remote set

	h.tell("enable")
	if s := h.until("enable after attach", func(s said) bool { return s.Event == "enabled" }); !strings.Contains(s.Error, "needs_triage_model") {
		t.Fatalf("enable after attach: %q", s.Error)
	}
	if got := h.kept().owner.Owner; got != capabilitywire.OwnerBuiltin {
		t.Fatalf("the refused enable changed the owner to %q", got)
	}
	h.tell("switch extension")
	if s := h.until("successor readiness after attach", func(s said) bool { return s.Event == "switched" }); s.Error == "" {
		t.Fatal("an attached remote program became the Inbox successor")
	}
	if got := h.kept().owner.Owner; got != capabilitywire.OwnerBuiltin {
		t.Fatalf("the refused switch changed the owner to %q", got)
	}

	var m map[string]any
	if err := json.Unmarshal(larkext.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = "9.9.9"
	config := m["configuration"].(map[string]any)
	properties := config["properties"].(map[string]any)
	properties["triage_rules"] = map[string]any{"type": "string", "title": "Triage rules"}
	raw, _ := json.Marshal(m)
	dir := filepath.Join(h.dir, "pkg-attached-upgrade")
	h.pack(dir, raw, candidateExecutable(t))
	h.tell("preview-up " + dir)
	if s := h.until("the attached upgrade preview", func(s said) bool { return s.Event == "previewed" }); !strings.Contains(s.Error, "detach") {
		t.Fatalf("upgrade preview after attach: %q", s.Error)
	}
}

func candidateExecutable(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

// The rules for Inbox extensions, a sorting rule of the user's and a model that sorts, hold for every package but the
// verified one that only feeds the hub's connector: for the same one from elsewhere, and for one with an Inbox of its own.
func TestInboxRulesHoldForEveryOtherPackage(t *testing.T) {
	with := func(id string, connectors ...map[string]any) []byte {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(larkext.Manifest, &m); err != nil {
			t.Fatal(err)
		}
		m["id"] = id
		contributes := m["contributes"].(map[string]any)
		if id != "lark" {
			contributes = map[string]any{}
		}
		have, _ := contributes["connectors"].([]any)
		for _, c := range connectors {
			have = append(have, c)
		}
		contributes["connectors"], m["contributes"] = have, contributes
		out, _ := json.Marshal(m)
		return out
	}
	own := map[string]any{"id": "exampleinbox", "name": "Example", "capabilities": []string{"status", "inbox"}, "kinds": []string{"dm"}}
	const needsModel = "needs_triage_model"
	for name, c := range map[string]struct {
		manifest []byte
		official bool
		refusal  string
	}{
		"the verified feeder":                     {larkext.Manifest, true, ""},
		"the same package from a directory":       {larkext.Manifest, false, needsModel},
		"verified, with an Inbox of its own":      {with("lark", own), true, needsModel},
		"verified, but another extension's":       {with("example", own), true, needsModel},
		"a directory's, with an Inbox of its own": {with("example", own), false, needsModel},
	} {
		t.Run(name, func(t *testing.T) {
			h := newInboxDrill(t)
			if err := h.d.DeleteExtension(t.Context(), h.row.ID); err != nil {
				t.Fatal(err)
			}
			h.install(c.manifest, c.official)
			h.row.Enabled = false
			if err := h.d.PutExtension(t.Context(), h.row); err != nil {
				t.Fatal(err)
			}
			h.id = h.row.ID
			h.start("")
			h.tell("enable")
			s := h.until("the answer", func(s said) bool { return s.Event == "enabled" })
			if c.refusal == "" && s.Error != "" || c.refusal != "" && !strings.Contains(s.Error, c.refusal) {
				t.Fatalf("switched on: %q, want %q", s.Error, c.refusal)
			}
		})
	}

	// Installing asks for the sorting rule, and leaves a reserved connector to verified packages.
	h := newInboxDrill(t)
	h.start("")
	self, _ := os.Executable()
	for id, want := range map[string]string{"example": extension.TriageRulesField, "lark": inboxjob.ConnectorID} {
		dir := filepath.Join(h.dir, "pkg-"+id)
		h.pack(dir, with(id, own), self)
		h.tell("preview " + dir)
		if s := h.until("the preview", func(s said) bool { return s.Event == "previewed" }); !strings.Contains(s.Error, want) {
			t.Errorf("a directory's %s: %q, want a refusal about %s", id, s.Error, want)
		}
	}
}
