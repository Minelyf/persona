package archiveread

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// legacyRecord is the exact envelope the root agentArchive declared before the move: same field order, tags and
// omitempty rules. Byte-equivalence between it and Record is the wire-compatibility gate for the setting JSON.
type legacyRecord struct {
	Session       proto.Session        `json:"session"`
	Archived      bool                 `json:"archived"`
	ReadOnlyCodex bool                 `json:"read_only_codex,omitempty"`
	ChangedAt     time.Time            `json:"changed_at"`
	ClosedAt      time.Time            `json:"closed_at,omitempty"`
	Source        *proto.ArchiveSource `json:"source,omitempty"`
}

func TestRecordJSONIsByteEquivalentToLegacyEnvelope(t *testing.T) {
	changed := time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC)
	closed := changed.Add(2 * time.Minute)
	source := &proto.ArchiveSource{Kind: proto.ArchiveSourceAutoClosed, Client: "hub", Tool: "auto"}
	session := proto.Session{MachineID: "mac", SessionID: "sess-1", Agent: "claude", Status: proto.StatusOffline}

	cases := []struct {
		name string
		rec  Record
		old  legacyRecord
	}{
		{
			name: "minimal archived",
			rec:  Record{Session: KeepSession(session), Archived: true, ChangedAt: changed},
			old:  legacyRecord{Session: session, Archived: true, ChangedAt: changed},
		},
		{
			name: "all optional fields",
			rec: Record{Session: KeepSession(session), Archived: true, ReadOnlyCodex: true, ChangedAt: changed,
				ClosedAt: closed, Source: source},
			old: legacyRecord{Session: session, Archived: true, ReadOnlyCodex: true, ChangedAt: changed,
				ClosedAt: closed, Source: source},
		},
		{
			name: "restored with zero closed and source",
			rec:  Record{Session: KeepSession(session), Archived: false, ChangedAt: changed},
			old:  legacyRecord{Session: session, Archived: false, ChangedAt: changed},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.rec)
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(tc.old)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("Record JSON diverged from the legacy envelope:\n got %s\nwant %s", got, want)
			}
			if strings.Contains(string(got), "wrote") {
				t.Fatalf("in-memory write stamp leaked into JSON: %s", got)
			}
		})
	}
}

func TestRecordJSONLegacyFixtureDecodes(t *testing.T) {
	// A hand-written store line in the old format, including the optional fields and an unknown future-ish source.
	raw := `{"session":{"machine_id":"mac","session_id":"sess-9","agent":"codex"},"archived":true,` +
		`"read_only_codex":true,"changed_at":"2026-12-19T01:02:03Z",` +
		`"closed_at":"2026-12-19T01:04:03Z","source":{"kind":"auto_closed","client":"hub"}}`
	var rec Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Archived || !rec.ReadOnlyCodex || rec.Session.SessionID != "sess-9" || rec.Session.MachineID != "mac" {
		t.Fatalf("legacy fixture decoded wrong: %+v", rec)
	}
	if !rec.ChangedAt.Equal(time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC)) ||
		!rec.ClosedAt.Equal(time.Date(2026, 12, 19, 1, 4, 3, 0, time.UTC)) {
		t.Fatalf("timestamps wrong: changed=%v closed=%v", rec.ChangedAt, rec.ClosedAt)
	}
	if rec.Source == nil || rec.Source.Kind != proto.ArchiveSourceAutoClosed {
		t.Fatalf("source wrong: %+v", rec.Source)
	}
	// Re-encoding keeps the envelope tags and the optional fields.
	out, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"session"`, `"archived":true`, `"read_only_codex":true`,
		`"changed_at":"2026-12-19T01:02:03Z"`, `"closed_at":"2026-12-19T01:04:03Z"`, `"source":{`} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("re-encoded JSON missing %s: %s", want, out)
		}
	}
}

func TestStampWriteIsInMemoryOnly(t *testing.T) {
	rec := Record{Archived: true}
	if rec.wrote != 0 {
		t.Fatal("zero-value record carries a write stamp")
	}
	rec.StampWrite(7)
	if rec.wrote != 7 {
		t.Fatalf("StampWrite = %d, want 7", rec.wrote)
	}
	raw, _ := json.Marshal(rec)
	if strings.Contains(string(raw), "wrote") {
		t.Fatalf("stamp serialized: %s", raw)
	}
}

func TestActiveAfterBoundaries(t *testing.T) {
	changed := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	updated := changed.Add(-time.Hour)
	closed := changed.Add(30 * time.Minute)

	// No own update time: the archive change time is the floor (#13710/#14520).
	if got := (Record{ChangedAt: changed}).ActiveAfter(); !got.Equal(changed) {
		t.Fatalf("zero UpdatedAt: %v want %v", got, changed)
	}
	// A normal row uses its last update.
	if got := (Record{Session: storedSession{UpdatedAt: updated}, ChangedAt: changed}).ActiveAfter(); !got.Equal(updated) {
		t.Fatalf("UpdatedAt: %v want %v", got, updated)
	}
	// A close fence after the update wins: activity while closing is not new (#4372).
	rec := Record{Session: storedSession{UpdatedAt: updated}, ChangedAt: changed, ClosedAt: closed}
	if got := rec.ActiveAfter(); !got.Equal(closed) {
		t.Fatalf("ClosedAt: %v want %v", got, closed)
	}
}

func TestActiveWriteMarkFenceAndActivity(t *testing.T) {
	changed := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	rec := Record{Session: storedSession{UpdatedAt: changed}, ChangedAt: changed}
	rec.StampWrite(5)

	// A row read before the record's write (mark < wrote) cannot restore it.
	if rec.Active(proto.Session{UpdatedAt: changed.Add(time.Hour)}, 4) {
		t.Fatal("stale-mark row restored an archived record")
	}
	// At or after the write, newer activity restores.
	if !rec.Active(proto.Session{UpdatedAt: changed.Add(time.Hour)}, 5) {
		t.Fatal("newer activity did not restore")
	}
	// Activity at or before the floor does not.
	if rec.Active(proto.Session{UpdatedAt: changed.Add(-time.Minute)}, 5) {
		t.Fatal("older activity restored the record")
	}
}

func TestPersonaOnly(t *testing.T) {
	base := Record{Archived: true}
	if base.PersonaOnly() {
		t.Fatal("plain archive is not persona-only")
	}
	if (Record{ReadOnlyCodex: true}).PersonaOnly() {
		t.Fatal("read-only codex without Archived must not count")
	}
	if !(Record{Archived: true, ReadOnlyCodex: true}).PersonaOnly() {
		t.Fatal("archived read-only codex is persona-only")
	}
	auto := Record{Archived: true, Source: &proto.ArchiveSource{Kind: proto.ArchiveSourceAutoClosed}}
	if !auto.PersonaOnly() {
		t.Fatal("auto-closed source is persona-only")
	}
	task := Record{Archived: true, Source: &proto.ArchiveSource{Kind: proto.ArchiveSourceTaskRetired}}
	if task.PersonaOnly() {
		t.Fatal("task-retired source is not persona-only")
	}
}

func TestSessionIDOfUsesAgyAliasPrefix(t *testing.T) {
	// An identified Antigravity pane is keyed under the conversation id listed first among aliases, not the pane id.
	agy := proto.Session{Agent: "agy", PaneID: "w1:p1", SessionID: "agy-pane-9"}
	agy.SetAliases([]string{"agy-conv-1", "agy-pane-9"})
	if got := SessionIDOf(agy); got != "agy-conv-1" {
		t.Fatalf("agy SessionIDOf = %q, want first alias agy-conv-1", got)
	}
	// Without a pane or aliases the exact session id is the key.
	plain := proto.Session{Agent: "claude", SessionID: "sess-7"}
	if got := SessionIDOf(plain); got != "sess-7" {
		t.Fatalf("plain SessionIDOf = %q, want sess-7", got)
	}
	// An agy row without aliases falls back to its session id.
	noAlias := proto.Session{Agent: "agy", PaneID: "w1:p1", SessionID: "agy-pane-2"}
	if got := SessionIDOf(noAlias); got != "agy-pane-2" {
		t.Fatalf("agy without aliases SessionIDOf = %q", got)
	}
}

func TestSplitTailPreservesKeyOrder(t *testing.T) {
	records := map[string]Record{
		"k1": {Archived: true},
		"k2": {Archived: false},
		"k3": {Archived: true},
		"k4": {Archived: false},
	}
	restored, archived := SplitTail(records, []string{"k3", "k1", "k4", "k2"})
	if strings.Join(restored, ",") != "k4,k2" {
		t.Fatalf("restored order = %v, want k4,k2", restored)
	}
	if strings.Join(archived, ",") != "k3,k1" {
		t.Fatalf("archived order = %v, want k3,k1", archived)
	}
	// Missing keys read as the zero record (restored) and are still partitioned deterministically.
	r, a := SplitTail(records, []string{"missing"})
	if len(r) != 1 || len(a) != 0 {
		t.Fatalf("missing key split wrong: restored=%v archived=%v", r, a)
	}
}

func TestChangedAtAndNextChangedAt(t *testing.T) {
	if ChangedAt(time.Time{}) != nil {
		t.Fatal("zero time must map to nil")
	}
	tm := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	if got := ChangedAt(tm); got == nil || !got.Equal(tm) {
		t.Fatalf("ChangedAt = %v, want %v", got, tm)
	}

	prev := tm
	// A later clock reading is used as-is (normalized to UTC).
	next := NextChangedAt(prev, tm.Add(5*time.Second).In(time.FixedZone("x", 3600)))
	if !next.Equal(prev.Add(5*time.Second)) || next.Location() != time.UTC {
		t.Fatalf("NextChangedAt forward = %v", next)
	}
	// A repeated or backwards wall clock still advances by one nanosecond, keeping markers strictly increasing.
	for _, now := range []time.Time{prev, prev.Add(-time.Hour)} {
		got := NextChangedAt(prev, now)
		if !got.After(prev) || !got.Equal(prev.Add(time.Nanosecond)) {
			t.Fatalf("NextChangedAt(%v) = %v, want prev+1ns", now, got)
		}
	}
}

// A record that takes the place of another keeps whose chat it is and that it is from Orca, when the row that it is made of says neither: a
// chat that Orca lists no more is listed from its transcript. It is read back so, and nothing else of the new record is another's.
func TestARecordKeepsWhereTheChatCameFrom(t *testing.T) {
	row := func(source, instance string, bot *proto.BotRef) Record {
		s := proto.Session{MachineID: "mac", SessionID: "chat", Title: "now", SourceKind: source, SourceInstanceID: instance}
		s.SetBot(bot)
		return Record{Session: KeepSession(s)}
	}
	helper, second := &proto.BotRef{ID: "b1", Name: "Helper"}, &proto.BotRef{ID: "b2", Name: "Second"}
	fromOrca, transcript := row(proto.SourceRuntime, proto.EngineOrca, helper), row("", "", nil)
	twice := row("", "", nil)
	twice.Orca = true
	for _, tc := range []struct {
		what       string
		old, now   Record
		orca, flag bool
		bot        proto.BotID
	}{
		{"listed from its transcript", fromOrca, transcript, true, true, "b1"},
		{"and once more", twice, transcript, true, true, ""},
		{"listed by Orca again", twice, row(proto.SourceRuntime, proto.EngineOrca, nil), true, false, ""},
		{"another bot's now", fromOrca, row(proto.SourceRuntime, proto.EngineOrca, second), true, false, "b2"},
		{"another tool's all the while", row(proto.SourceRuntime, "another", nil), transcript, false, false, ""},
		{"the first record", Record{}, transcript, false, false, ""},
	} {
		tc.now.Replaces(tc.old)
		raw, err := json.Marshal(tc.now)
		var back Record
		if err != nil || json.Unmarshal(raw, &back) != nil {
			t.Fatalf("%s: %v", tc.what, err)
		}
		for when, rec := range map[string]Record{"now": tc.now, "read back": back} {
			got := rec.Session.Expand()
			if rec.OfOrca() != tc.orca || rec.Orca != tc.flag || rec.OfBot() != (tc.bot != "") || tc.bot != "" && got.Bot().ID != tc.bot || got.Title != "now" || got.SourceKind != tc.now.Session.SourceKind {
				t.Errorf("%s, %s: from Orca %t (%t), a bot's %t: %s", tc.what, when, rec.OfOrca(), rec.Orca, rec.OfBot(), raw)
			}
		}
	}
}

// Who asks whose chat a session is hears that it is from Orca, whatever its record was last made of. The row that apps get says where it is listed.
func TestTheArchiveSaysWhatIsFromOrca(t *testing.T) {
	kept := Record{Session: KeepSession(proto.Session{MachineID: "mac", SessionID: "chat"}), Archived: true, Orca: true}
	other := Record{Session: KeepSession(proto.Session{MachineID: "mac", SessionID: "other"}), Archived: true}
	records := map[string]Record{RuntimeListID("mac", "chat"): kept, RuntimeListID("mac", "other"): other}
	var p Publication
	if row, ok, read := p.Row("mac", "chat"); ok || read || row.FromOrca() {
		t.Errorf("before it is read: %+v, %t, %t", row, ok, read)
	}
	p.Store(&records)
	for session, want := range map[string][2]bool{"chat": {true, true}, "other": {true, false}, "gone": {}} {
		if row, ok, read := p.Row("mac", session); !read || ok != want[0] || row.FromOrca() != want[1] {
			t.Errorf("%s: %+v, %t, %t", session, row, ok, read)
		}
	}
	if row, _, _ := p.Row("win", "chat"); row.FromOrca() {
		t.Error("the same id on another computer")
	}
	if row := Row(kept); row.FromOrca() {
		t.Errorf("its row in the archive: %+v", row)
	}
}

// Whose chat it is is kept with a session. That its bot is blocked, or that it is the bot's open Home Chat, is said by the list of now alone: a
// record that said it would keep the chat back after the rule is lifted.
func TestARecordDoesNotKeepThatTheBotIsBlocked(t *testing.T) {
	row := proto.Session{MachineID: "mac", SessionID: "chat"}
	row.SetBot(&proto.BotRef{ID: "b1", Name: "Helper", Home: true, Blocked: true})
	kept := Snapshot(row)
	if got := kept.Bot(); got == nil || *got != (proto.BotRef{ID: "b1", Name: "Helper"}) || !row.Bot().Blocked {
		t.Errorf("kept %+v of %+v", got, row.Bot())
	}
}

// Whoever was answered without the archive is told again once it is read, and only then: an archive that is read at once changes nothing.
func TestAnArchiveThatIsReadLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		records, told := map[string]Record{}, 0
		publish := func(p *Publication, want int) {
			t.Helper()
			p.First(&records, func() { told++ })
			if synctest.Wait(); told != want || p.Load() != &records {
				t.Errorf("told %d times, want %d", told, want)
			}
		}
		var once, late Publication
		publish(&once, 0)
		failed := errors.New("not read")
		if late.Unread(failed) != failed || late.Load() != nil {
			t.Error("what could not be read is there")
		}
		publish(&late, 1)
		publish(&late, 1)
	})
}
