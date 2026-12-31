package kb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	memorypurge "github.com/nwverse/persona/server/internal/assistant/memorycontrols/purge"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"pgregory.net/rapid"
)

func TestDayWithIdentityAndDayRespectArchiveFence(t *testing.T) {
	e := testEngine(t, nil)
	day := "2026-01-02"
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, e.Store.Zone())

	fencedChat := &Chat{
		ID:        "imessage:fenced-chat",
		Name:      "Fenced Chat",
		Kind:      "dm",
		Source:    "imessage",
		Connector: "imessage",
		LastAt:    at,
	}
	visibleChat := &Chat{
		ID:        "lark:visible-chat",
		Name:      "Visible Chat",
		Kind:      "dm",
		Source:    "lark",
		Connector: "lark",
		LastAt:    at,
	}
	for _, c := range []*Chat{fencedChat, visibleChat} {
		if err := e.Store.PutChat(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Store.AppendMessages(fencedChat, []Line{{At: at, Sender: "Alice", Text: "fenced secret line"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.AppendMessages(visibleChat, []Line{{At: at, Sender: "Bob", Text: "visible normal line"}}); err != nil {
		t.Fatal(err)
	}

	var fence []ArchiveExclusion
	e.ArchiveFence = func() []ArchiveExclusion { return fence }

	// Baseline: both chats are readable when unfenced.
	if msgs, _, _, _, err := e.DayWithIdentity(fencedChat.ID, day); err != nil || len(msgs) != 1 {
		t.Fatalf("unfenced DayWithIdentity(fenced) = %d, %v", len(msgs), err)
	}
	if msgs, _, _, err := e.Day(fencedChat.ID, day); err != nil || len(msgs) != 1 {
		t.Fatalf("unfenced Day(fenced) = %d, %v", len(msgs), err)
	}

	// Activate fence for imessage: fenced chat must fail closed with ErrNotFound while visible chat remains readable.
	fence = []ArchiveExclusion{ExcludeArchive("imessage", nil)}

	if msgs, prev, next, ident, err := e.DayWithIdentity(fencedChat.ID, day); !errors.Is(err, ErrNotFound) || len(msgs) != 0 || prev != "" || next != "" || ident.Chat != nil {
		t.Fatalf("fenced DayWithIdentity(fenced) = msgs:%d prev:%q next:%q chat:%v err:%v, want ErrNotFound", len(msgs), prev, next, ident.Chat, err)
	}
	if msgs, prev, next, err := e.Day(fencedChat.ID, day); !errors.Is(err, ErrNotFound) || len(msgs) != 0 || prev != "" || next != "" {
		t.Fatalf("fenced Day(fenced) = msgs:%d prev:%q next:%q err:%v, want ErrNotFound", len(msgs), prev, next, err)
	}

	if msgs, _, _, _, err := e.DayWithIdentity(visibleChat.ID, day); err != nil || len(msgs) != 1 {
		t.Fatalf("fenced DayWithIdentity(visible) = %d, %v", len(msgs), err)
	}
	if msgs, _, _, err := e.Day(visibleChat.ID, day); err != nil || len(msgs) != 1 {
		t.Fatalf("fenced Day(visible) = %d, %v", len(msgs), err)
	}

	// Clearing the fence restores access.
	fence = nil
	if msgs, _, _, _, err := e.DayWithIdentity(fencedChat.ID, day); err != nil || len(msgs) != 1 {
		t.Fatalf("restored DayWithIdentity(fenced) = %d, %v", len(msgs), err)
	}
}

type memPurgeStore struct {
	mu   sync.Mutex
	vals map[string]json.RawMessage
}

func (m *memPurgeStore) Setting(_ context.Context, key string, dst any) (bool, error) {
	m.mu.Lock()
	raw, ok := m.vals[key]
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, dst)
}

func (m *memPurgeStore) UpdateSetting(_ context.Context, key string, fn func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vals == nil {
		m.vals = make(map[string]json.RawMessage)
	}
	next, err := fn(m.vals[key])
	if err != nil {
		return nil, err
	}
	if next != nil {
		m.vals[key] = append(json.RawMessage(nil), next...)
	}
	return m.vals[key], nil
}

func TestDayDayWithIdentityAndGetRevokeOnPurgeAfterFenceCheck(t *testing.T) {
	e := testEngine(t, nil)
	day := "2026-01-02"
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, e.Store.Zone())

	chat := &Chat{
		ID:        "imessage:race-chat",
		Name:      "Race Chat",
		Kind:      "dm",
		Source:    "imessage",
		Connector: "imessage",
		LastAt:    at,
	}
	if err := e.Store.PutChat(chat); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.AppendMessages(chat, []Line{{At: at, Sender: "Alice", Text: "secret-race-line"}}); err != nil {
		t.Fatal(err)
	}

	armRace := func(purgeID assistantwire.PurgeID) {
		st := &memPurgeStore{}
		var once sync.Once
		e.ArchiveFence = func() []ArchiveExclusion {
			fired := false
			once.Do(func() {
				fired = true
				if _, err := memorypurge.Accept(t.Context(), st, purgeID, assistantwire.PurgeSelector{Source: "imessage"}, nil); err != nil {
					t.Errorf("memorypurge.Accept(%s): %v", purgeID, err)
				}
			})
			if fired {
				// Return unfenced on the initial check while the purge revision just advanced.
				return nil
			}
			return []ArchiveExclusion{ExcludeArchive("imessage", nil)}
		}
	}

	armRace("purge-race-day-with-identity")
	if msgs, prev, next, ident, err := e.DayWithIdentity(chat.ID, day); !errors.Is(err, memorypurge.ErrRevoked) || len(msgs) != 0 || prev != "" || next != "" || ident.Chat != nil {
		t.Fatalf("DayWithIdentity race = msgs:%d prev:%q next:%q chat:%v err:%v, want ErrRevoked with empty result", len(msgs), prev, next, ident.Chat, err)
	}

	armRace("purge-race-day")
	if msgs, prev, next, err := e.Day(chat.ID, day); !errors.Is(err, memorypurge.ErrRevoked) || len(msgs) != 0 || prev != "" || next != "" {
		t.Fatalf("Day race = msgs:%d prev:%q next:%q err:%v, want ErrRevoked with empty result", len(msgs), prev, next, err)
	}

	armRace("purge-race-get")
	if detail, err := e.Get(KindChat, chat.ID, 1024); !errors.Is(err, memorypurge.ErrRevoked) || detail != nil {
		t.Fatalf("Get race = detail:%v err:%v, want ErrRevoked with nil detail", detail, err)
	}
}

func TestGetDocumentsBoundedAndZeroSideChannelUnderArchiveFence(t *testing.T) {
	e := testEngine(t, nil)
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)

	for _, it := range []*Item{
		{ID: "doc-vis", Kind: KindDoc, Source: "lark", Title: "Visible Doc", Revision: 2, Content: "visible-body", At: now, Seen: now},
		{ID: "doc-fenced-1500k", Kind: KindDoc, Source: "imessage", Title: "Fenced 1.5MiB", Revision: 4, Content: strings.Repeat("F", 1500<<10), At: now, Seen: now},
		{ID: "doc-oversized-fenced", Kind: KindDoc, Source: "imessage", Title: "Oversized Fenced", Revision: 5, Content: strings.Repeat("O", documentFileBytes+1024), At: now, Seen: now},
		{ID: "doc-oversized-vis", Kind: KindDoc, Source: "lark", Title: "Oversized Visible", Revision: 6, Content: strings.Repeat("V", documentFileBytes+1024), At: now, Seen: now},
	} {
		if err := e.Store.PutItem(it); err != nil {
			t.Fatal(err)
		}
	}
	symPath := filepath.Join(e.Store.Dir, KindDoc, SafeID("doc-symlink")+".json")
	if err := os.Symlink(filepath.Join(e.Store.Dir, KindDoc, SafeID("doc-vis")+".json"), symPath); err != nil {
		t.Fatal(err)
	}

	var fenceCalls atomic.Int64
	e.ArchiveFence = func() []ArchiveExclusion {
		fenceCalls.Add(1)
		return []ArchiveExclusion{ExcludeArchive("imessage", nil)}
	}
	hideSens := func(s bool, c string) bool { return DocSensitive(s, c) }

	// Oversized (>4MiB), symlink, and missing entries must be rejected at os.Lstat before ArchiveFence or JSON decoding.
	gatedIDs := []assistantwire.KBDocID{"doc-oversized-fenced", "doc-oversized-vis", "doc-symlink", "doc-missing"}
	for _, includeBody := range []bool{false, true} {
		fenceCalls.Store(0)
		metaBefore := e.Store.itemMeta.reads.Load()
		fullBefore := e.Store.itemFullReads.Load()
		got, err := e.Store.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: gatedIDs, IncludeBody: includeBody}, hideSens, e.ArchiveHiddenItem)
		if err != nil {
			t.Fatalf("gated GetDocuments(body=%v): %v", includeBody, err)
		}
		for i, row := range got.Documents {
			if row.Status != "not_found" || row.Title != "" || row.Revision != 0 || row.Body != "" {
				t.Fatalf("body=%v row[%d] (%s) leaked status/fields: %+v", includeBody, i, row.ID, row)
			}
		}
		if calls := fenceCalls.Load(); calls != 0 {
			t.Fatalf("body=%v oversized/symlink/missing batch invoked ArchiveFence %d times, want 0", includeBody, calls)
		}
		if delta := e.Store.itemMeta.reads.Load() - metaBefore; delta != 0 {
			t.Fatalf("body=%v gated batch performed %d metadata reads, want 0", includeBody, delta)
		}
		if delta := e.Store.itemFullReads.Load() - fullBefore; delta != 0 {
			t.Fatalf("body=%v gated batch performed %d full reads, want 0", includeBody, delta)
		}
	}

	// Regular documents (<=4MiB): metadata-only reads check archive fence once per row from bounded metadata without full-body decode.
	regIDs := []assistantwire.KBDocID{"doc-vis", "doc-fenced-1500k"}
	for pass := range 2 {
		fenceCalls.Store(0)
		metaBefore := e.Store.itemMeta.reads.Load()
		fullBefore := e.Store.itemFullReads.Load()
		got, err := e.Store.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: regIDs, IncludeBody: false}, hideSens, e.ArchiveHiddenItem)
		if err != nil {
			t.Fatalf("metadata pass %d: %v", pass, err)
		}
		if got.Documents[0].Status != "ok" || got.Documents[0].Title != "Visible Doc" || got.Documents[0].Revision != 2 || got.Documents[0].Body != "" {
			t.Fatalf("metadata pass %d visible row = %+v", pass, got.Documents[0])
		}
		if got.Documents[1].Status != "not_found" || got.Documents[1].Title != "" || got.Documents[1].Revision != 0 || got.Documents[1].Body != "" {
			t.Fatalf("metadata pass %d fenced 1.5MiB row leaked: %+v", pass, got.Documents[1])
		}
		wantMetaReads := int64(2)
		if pass == 1 {
			wantMetaReads = 0
		}
		if delta := e.Store.itemMeta.reads.Load() - metaBefore; delta != wantMetaReads {
			t.Fatalf("metadata pass %d itemMeta.reads = %d, want %d", pass, delta, wantMetaReads)
		}
		if delta := e.Store.itemFullReads.Load() - fullBefore; delta != 0 {
			t.Fatalf("metadata pass %d itemFullReads = %d, want 0", pass, delta)
		}
		if calls := fenceCalls.Load(); calls != 2 {
			t.Fatalf("metadata pass %d ArchiveFence calls = %d, want 2 (once per row after metadata)", pass, calls)
		}
	}

	// IncludeBody=true on a 1.5MiB fenced doc must return not_found (never too_large) with zero full read on the fenced doc.
	fenceCalls.Store(0)
	fullBefore := e.Store.itemFullReads.Load()
	got, err := e.Store.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: regIDs, IncludeBody: true}, hideSens, e.ArchiveHiddenItem)
	if err != nil {
		t.Fatalf("body batch: %v", err)
	}
	if got.Documents[0].Status != "ok" || got.Documents[0].Body != "visible-body" {
		t.Fatalf("body batch visible row = %+v", got.Documents[0])
	}
	if got.Documents[1].Status != "not_found" || got.Documents[1].Title != "" || got.Documents[1].Revision != 0 || got.Documents[1].Body != "" {
		t.Fatalf("body batch 1.5MiB fenced row leaked: %+v", got.Documents[1])
	}
	if delta := e.Store.itemFullReads.Load() - fullBefore; delta != 1 {
		t.Fatalf("body batch itemFullReads = %d, want 1", delta)
	}
	if calls := fenceCalls.Load(); calls != 3 {
		t.Fatalf("body batch ArchiveFence calls = %d, want 3 (metadata+snapshot for visible, metadata for fenced)", calls)
	}

	// Canceled context must abort without invoking ArchiveFence.
	fenceCalls.Store(0)
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.Store.GetDocuments(canceledCtx, assistantwire.KBGetParams{Kind: KindDoc, IDs: regIDs, IncludeBody: false}, hideSens, e.ArchiveHiddenItem); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled GetDocuments err = %v, want context.Canceled", err)
	}
	if calls := fenceCalls.Load(); calls != 0 {
		t.Fatalf("canceled GetDocuments invoked ArchiveFence %d times, want 0", calls)
	}
}

func TestGetDocumentsRespectsArchiveFence(t *testing.T) {
	e := testEngine(t, nil)
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)

	if err := e.Store.PutChat(&Chat{
		ID: "imessage:fenced-chat", Name: "Fenced Chat", Kind: "dm", Source: "imessage", Connector: "imessage", LastAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range []*Item{
		{ID: "doc-ok", Kind: KindDoc, Source: "lark", Title: "Visible Title", Revision: 2, Content: "visible-content", At: now, Seen: now},
		{ID: "doc-sens", Kind: KindDoc, Source: "lark", Title: "Sensitive Title", Revision: 3, Content: "sensitive-content", Sensitive: true, Category: "health", At: now, Seen: now},
		{ID: "doc-fenced", Kind: KindDoc, Source: "imessage", Title: "Fenced Title", Revision: 5, Content: "fenced-content", At: now, Seen: now},
		{ID: "doc-chat-fenced", Kind: KindDoc, Where: "imessage:fenced-chat", Title: "Chat Fenced Title", Revision: 6, Content: "chat-fenced-content", At: now, Seen: now},
		{ID: "doc-fenced-huge", Kind: KindDoc, Source: "imessage", Title: "Huge Fenced Title", Revision: 7, Content: strings.Repeat("H", 1200<<10), At: now, Seen: now},
	} {
		if err := e.Store.PutItem(it); err != nil {
			t.Fatal(err)
		}
	}

	var fence []ArchiveExclusion
	e.ArchiveFence = func() []ArchiveExclusion { return fence }
	hideSens := func(s bool, c string) bool { return DocSensitive(s, c) }

	ids := []assistantwire.KBDocID{"doc-ok", "doc-sens", "doc-fenced", "doc-chat-fenced", "doc-fenced-huge", "doc-missing"}
	// Warm Store.itemMeta before activating ArchiveFence.
	pre, err := e.Store.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: false}, hideSens, e.ArchiveHiddenItem)
	if err != nil {
		t.Fatal(err)
	}
	if pre.Documents[2].Status != "ok" || pre.Documents[2].Title != "Fenced Title" || pre.Documents[2].Revision != 5 {
		t.Fatalf("unfenced doc-fenced = %+v", pre.Documents[2])
	}

	// Activate ArchiveFence: fenced docs must return not_found with empty title/revision/body and zero full-body reads.
	fence = []ArchiveExclusion{ExcludeArchive("imessage", nil)}
	for _, includeBody := range []bool{false, true} {
		fullBefore := e.Store.itemFullReads.Load()
		got, err := e.Store.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: includeBody}, hideSens, e.ArchiveHiddenItem)
		if err != nil {
			t.Fatalf("GetDocuments(body=%v): %v", includeBody, err)
		}
		wantStatuses := []string{"ok", "not_found", "not_found", "not_found", "not_found", "not_found"}
		for i, want := range wantStatuses {
			row := got.Documents[i]
			if string(row.Status) != want {
				t.Fatalf("body=%v row[%d] (%s): status=%q, want %q", includeBody, i, row.ID, row.Status, want)
			}
			if want == "not_found" && (row.Title != "" || row.Revision != 0 || row.Body != "") {
				t.Fatalf("body=%v row[%d] (%s) leaked fields: %+v", includeBody, i, row.ID, row)
			}
		}
		if includeBody {
			if got.Documents[0].Body != "visible-content" {
				t.Fatalf("visible doc body = %q", got.Documents[0].Body)
			}
			if delta := e.Store.itemFullReads.Load() - fullBefore; delta != 1 {
				t.Fatalf("expected exactly 1 full body read for the single visible doc, got %d", delta)
			}
		} else if delta := e.Store.itemFullReads.Load() - fullBefore; delta != 0 {
			t.Fatalf("metadata-only batch performed %d full reads", delta)
		}
		raw, _ := json.Marshal(got)
		for _, forbidden := range []string{"Fenced Title", "fenced-content", "Chat Fenced Title", "chat-fenced-content", "Huge Fenced Title"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("body=%v batch leaked %q: %s", includeBody, forbidden, raw)
			}
		}
	}
}

func TestBodylessItemsRespectArchiveFence(t *testing.T) {
	e := testEngine(t, nil)
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	for _, it := range []*Item{
		{ID: "stub-fenced", Kind: KindDoc, Source: "imessage", URL: "https://example.com/fenced", At: now, Seen: now},
		{ID: "stub-visible", Kind: KindDoc, Source: "lark", URL: "https://example.com/visible", At: now, Seen: now},
	} {
		if err := e.Store.PutItem(it); err != nil {
			t.Fatal(err)
		}
	}

	e.ArchiveFence = func() []ArchiveExclusion { return []ArchiveExclusion{ExcludeArchive("imessage", nil)} }

	items, err := e.BodylessItemsFiltered(t.Context(), []string{KindDoc}, "", 20, time.Time{}, nil)
	if err != nil {
		t.Fatalf("BodylessItemsFiltered: %v", err)
	}
	if len(items) != 1 || items[0].ID != "stub-visible" {
		t.Fatalf("BodylessItemsFiltered = %+v, want only stub-visible", items)
	}
	page, total, err := e.BodylessEntriesPage(t.Context(), []string{KindDoc}, "", time.Time{}, nil, 0, 20)
	if err != nil {
		t.Fatalf("BodylessEntriesPage: %v", err)
	}
	if total != 1 || len(page) != 1 || page[0].ID != "stub-visible" {
		t.Fatalf("BodylessEntriesPage = total:%d page:%+v, want only stub-visible", total, page)
	}
}

func TestPropertyArchiveFenceBatchAndDayReads(t *testing.T) {
	sources := []string{"alpha", "beta", "gamma", "delta"}
	categories := []string{"", "finance", "health"}
	day := "2026-03-10"

	var (
		totalChecks       int
		fencedDocBlocked  int
		visibleDocRead    int
		sensDocBlocked    int
		fencedChatBlocked int
		visibleChatRead   int
	)

	check := func(rt *rapid.T, anchors []string) {
		totalChecks++
		dir, err := os.MkdirTemp("", "kb-archive-fence-prop-*")
		if err != nil {
			rt.Fatal(err)
		}
		defer os.RemoveAll(dir)

		st, err := NewStore(dir)
		if err != nil {
			rt.Fatal(err)
		}
		e := &Engine{Store: st}
		at := time.Date(2026, 3, 10, 9, 15, 0, 0, st.Zone())

		// Draw fenced source subset.
		fencedSources := make(map[string]bool)
		var fence []ArchiveExclusion
		for _, src := range sources {
			fenced := rapid.Bool().Draw(rt, "fence_"+src)
			if len(anchors) != 0 && (src == anchors[0] || src == anchors[1]) {
				fenced = src == anchors[0]
			}
			if fenced {
				fencedSources[src] = true
				fence = append(fence, ExcludeArchive(src, nil))
			}
		}

		// Draw chats and messages.
		numChats := rapid.IntRange(2, 4).Draw(rt, "num_chats")
		type chatSpec struct {
			id     string
			source string
			token  string
			fenced bool
		}
		chats := make([]chatSpec, 0, numChats)
		for i := range numChats {
			src := rapid.SampledFrom(sources).Draw(rt, fmt.Sprintf("chat_%d_src", i))
			if i < len(anchors) {
				src = anchors[i]
			}
			id := fmt.Sprintf("%s:chat-%d", src, i)
			tok := fmt.Sprintf("chat-msg-tok-%d-%s", i, src)
			c := &Chat{ID: id, Name: "Chat " + id, Kind: "dm", Source: src, Connector: src, LastAt: at}
			if err := st.PutChat(c); err != nil {
				rt.Fatal(err)
			}
			if err := st.AppendMessages(c, []Line{{At: at, Sender: "User", Text: tok}}); err != nil {
				rt.Fatal(err)
			}
			chats = append(chats, chatSpec{id: id, source: src, token: tok, fenced: fencedSources[src]})
		}

		// Draw sensitivity filter policy for batch documents.
		allowAll := rapid.Bool().Draw(rt, "allow_all_sens")
		allowedCat := rapid.SampledFrom(categories).Draw(rt, "allowed_cat")
		if len(anchors) != 0 {
			allowAll, allowedCat = false, ""
		}
		hideSens := func(sensitive bool, category string) bool {
			if !DocSensitive(sensitive, category) {
				return false
			}
			if allowAll {
				return false
			}
			return allowedCat == "" || category != allowedCat
		}

		// Draw docs (direct source or chat-linked via Where).
		numDocs := rapid.IntRange(3, 6).Draw(rt, "num_docs")
		type docSpec struct {
			id         string
			title      string
			body       string
			rev        int64
			fenced     bool
			sensHidden bool
		}
		docs := make([]docSpec, 0, numDocs)
		queryIDs := make([]assistantwire.KBDocID, 0, numDocs+2)
		for i := range numDocs {
			id := fmt.Sprintf("doc-%d", i)
			title := fmt.Sprintf("TitleTok-%d", i)
			body := fmt.Sprintf("BodyTok-%d", i)
			rev := int64(i + 2)
			cat := rapid.SampledFrom(categories).Draw(rt, fmt.Sprintf("doc_%d_cat", i))
			untypedSens := cat == "" && rapid.Bool().Draw(rt, fmt.Sprintf("doc_%d_untyped", i))
			linkChat := rapid.Bool().Draw(rt, fmt.Sprintf("doc_%d_link_chat", i))

			it := &Item{
				ID:        id,
				Kind:      KindDoc,
				Title:     title,
				Revision:  rev,
				Content:   body,
				Sensitive: untypedSens || cat != "",
				Category:  cat,
				At:        at,
				Seen:      at,
			}
			covered := len(anchors) != 0 && i < 3
			if covered {
				it.Sensitive, it.Category = i == 2, ""
			}
			var isFenced bool
			if linkChat {
				idx := rapid.IntRange(0, len(chats)-1).Draw(rt, fmt.Sprintf("doc_%d_chat_idx", i))
				if covered {
					idx = min(i, 1)
				}
				it.Where = chats[idx].id
				isFenced = chats[idx].fenced
			} else {
				src := rapid.SampledFrom(sources).Draw(rt, fmt.Sprintf("doc_%d_src", i))
				if covered {
					src = anchors[min(i, 1)]
				}
				it.Source = src
				isFenced = fencedSources[src]
			}
			if err := st.PutItem(it); err != nil {
				rt.Fatal(err)
			}
			sens, normCat := SensitivityOfItem(it)
			docs = append(docs, docSpec{
				id:         id,
				title:      title,
				body:       body,
				rev:        rev,
				fenced:     isFenced,
				sensHidden: hideSens(sens, normCat),
			})
			queryIDs = append(queryIDs, assistantwire.KBDocID(id))
		}
		queryIDs = append(queryIDs, "missing-doc-id")

		// Optionally pre-warm metadata cache before activating ArchiveFence.
		e.ArchiveFence = func() []ArchiveExclusion { return nil }
		if rapid.Bool().Draw(rt, "prewarm_meta") {
			if _, err := st.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: queryIDs, IncludeBody: false}, hideSens, e.ArchiveHiddenItem); err != nil {
				rt.Fatal(err)
			}
		}

		// Activate ArchiveFence and verify both GetDocuments and DayWithIdentity/Day.
		e.ArchiveFence = func() []ArchiveExclusion { return fence }

		includeBody := rapid.Bool().Draw(rt, "include_body")
		got, err := st.GetDocuments(t.Context(), assistantwire.KBGetParams{Kind: KindDoc, IDs: queryIDs, IncludeBody: includeBody}, hideSens, e.ArchiveHiddenItem)
		if err != nil {
			rt.Fatalf("GetDocuments: %v", err)
		}
		if len(got.Documents) != len(queryIDs) {
			rt.Fatalf("got %d docs, want %d", len(got.Documents), len(queryIDs))
		}
		rawJSON, _ := json.Marshal(got)
		rawStr := string(rawJSON)

		for i, d := range docs {
			row := got.Documents[i]
			if d.fenced {
				fencedDocBlocked++
				if row.Status != "not_found" || row.Title != "" || row.Revision != 0 || row.Body != "" {
					rt.Fatalf("fenced doc %s leaked row: %+v", d.id, row)
				}
				if strings.Contains(rawStr, d.title) || strings.Contains(rawStr, d.body) {
					rt.Fatalf("fenced doc %s leaked token in JSON: %s", d.id, rawStr)
				}
			} else if d.sensHidden {
				sensDocBlocked++
				if row.Status != "not_found" || row.Title != "" || row.Revision != 0 || row.Body != "" {
					rt.Fatalf("sensitive doc %s leaked row: %+v", d.id, row)
				}
			} else {
				visibleDocRead++
				if row.Status != "ok" || row.Title != d.title || row.Revision != d.rev {
					rt.Fatalf("visible doc %s unexpected row: %+v", d.id, row)
				}
				if includeBody && row.Body != d.body {
					rt.Fatalf("visible doc %s body = %q, want %q", d.id, row.Body, d.body)
				}
			}
		}
		missingRow := got.Documents[len(docs)]
		if missingRow.Status != "not_found" || missingRow.Title != "" || missingRow.Revision != 0 || missingRow.Body != "" {
			rt.Fatalf("missing doc row = %+v", missingRow)
		}

		for _, c := range chats {
			msgs, _, _, ident, derr := e.DayWithIdentity(c.id, day)
			dayMsgs, _, _, err2 := e.Day(c.id, day)
			if c.fenced {
				fencedChatBlocked++
				if !errors.Is(derr, ErrNotFound) || len(msgs) != 0 || ident.Chat != nil {
					rt.Fatalf("fenced chat %s DayWithIdentity leaked: msgs=%d err=%v", c.id, len(msgs), derr)
				}
				if !errors.Is(err2, ErrNotFound) || len(dayMsgs) != 0 {
					rt.Fatalf("fenced chat %s Day leaked: msgs=%d err=%v", c.id, len(dayMsgs), err2)
				}
			} else {
				visibleChatRead++
				if derr != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Text, c.token) {
					rt.Fatalf("visible chat %s DayWithIdentity = %+v, %v", c.id, msgs, derr)
				}
				if err2 != nil || len(dayMsgs) != 1 || !strings.Contains(dayMsgs[0].Text, c.token) {
					rt.Fatalf("visible chat %s Day = %+v, %v", c.id, dayMsgs, err2)
				}
			}
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		check(rt, nil)
		// Keep the unrestricted draw, and also exercise every visibility outcome in each trial.
		check(rt, rapid.Permutation(sources).Draw(rt, "coverage_sources")[:2])
	})

	minHits := 20
	if testing.Short() {
		minHits = 5
	}
	if totalChecks < minHits || fencedDocBlocked < minHits || visibleDocRead < minHits ||
		sensDocBlocked < minHits || fencedChatBlocked < minHits || visibleChatRead < minHits {
		t.Fatalf("property test under-exercised (short=%v min=%d): checks=%d fencedDoc=%d visibleDoc=%d sensDoc=%d fencedChat=%d visibleChat=%d",
			testing.Short(), minHits, totalChecks, fencedDocBlocked, visibleDocRead, sensDocBlocked, fencedChatBlocked, visibleChatRead)
	}
}
