package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	memorypurge "github.com/nwverse/persona/server/internal/assistant/memorycontrols/purge"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/rpc"
	"pgregory.net/rapid"
)

func TestKBDayAndExtensionDayRespectArchiveFence(t *testing.T) {
	ctx := t.Context()
	st := newKBStore()
	f := rootDayHub()
	f.grants = map[string]DocGrant{
		"owner-ext":   docGrant{owner: true},
		"finance-ext": docGrant{categories: []string{"finance"}},
		"plain-ext":   docGrant{},
	}
	s := kbServiceOn(t, f, st, t.TempDir(), nil)
	e := kbEng(t, s)

	day := "2026-01-02"
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, e.Store.Zone())
	fencedChat := &kb.Chat{ID: "imessage:fenced-chat", Name: "Fenced Chat", Kind: "dm", Source: "imessage", Connector: "imessage", LastAt: at}
	visibleChat := &kb.Chat{ID: "lark:visible-chat", Name: "Visible Chat", Kind: "dm", Source: "lark", Connector: "lark", LastAt: at}
	sensFinChat := &kb.Chat{
		ID: "lark:sens-fin-chat", Name: "Finance Chat", Kind: "dm", Source: "lark", Connector: "lark", LastAt: at,
		Tagging: kb.Tagging{SensitiveCategories: []string{"finance"}},
	}
	for _, c := range []*kb.Chat{fencedChat, visibleChat, sensFinChat} {
		if err := e.Store.PutChat(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Store.AppendMessages(fencedChat, []kb.Line{{At: at, Sender: "Alice", Text: "fenced-day-secret-token"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.AppendMessages(visibleChat, []kb.Line{{At: at, Sender: "Bob", Text: "visible-day-normal-token"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.AppendMessages(sensFinChat, []kb.Line{{At: at, Sender: "Carol", Text: "finance-day-secret-token"}}); err != nil {
		t.Fatal(err)
	}

	callRPC := func(ext, method, raw string) (any, error) {
		t.Helper()
		c := ctx
		if ext != "" {
			c = assistantwire.WithEntriesReader(c, ext)
		}
		out, ok, err := s.Request(c, method, json.RawMessage(raw))
		if !ok {
			t.Fatalf("%s not handled", method)
		}
		return out, err
	}
	isNotFound := func(err error) bool {
		var re *rpc.Error
		return errors.As(err, &re) && re.Code == "not_found"
	}

	fencedReq := `{"id":"imessage:fenced-chat","day":"2026-01-02"}`
	visibleReq := `{"id":"lark:visible-chat","day":"2026-01-02"}`
	sensFinReq := `{"id":"lark:sens-fin-chat","day":"2026-01-02"}`

	// Warm extension read cache and verify baseline visibility before fence activates.
	for _, ext := range []string{"", "owner-ext", "plain-ext"} {
		for _, method := range []string{assistantwire.MethodKBDay, assistantwire.MethodKBExtensionDay} {
			out, err := callRPC(ext, method, fencedReq)
			if err != nil {
				t.Fatalf("unfenced %s (ext=%q): %v", method, ext, err)
			}
			raw, _ := json.Marshal(out)
			if !strings.Contains(string(raw), "fenced-day-secret-token") {
				t.Fatalf("unfenced %s (ext=%q) missing message: %s", method, ext, raw)
			}
		}
	}

	// Activate ArchiveFence for imessage via pending purge.
	if _, err := memorypurge.Accept(ctx, st, "purge-imessage", assistantwire.PurgeSelector{Source: "imessage"}, nil); err != nil {
		t.Fatal(err)
	}

	// Fenced chat must be hidden from kb.day and kb.extension_day for every reader (including foreground and owner-ext).
	for _, ext := range []string{"", "owner-ext", "finance-ext", "plain-ext"} {
		for _, method := range []string{assistantwire.MethodKBDay, assistantwire.MethodKBExtensionDay} {
			out, err := callRPC(ext, method, fencedReq)
			if !isNotFound(err) {
				raw, _ := json.Marshal(out)
				t.Fatalf("fenced %s (ext=%q): err=%v out=%s, want not_found", method, ext, err, raw)
			}
		}
	}

	// HTTP day route must also hide the fenced chat for both owner and extension requests.
	for _, ext := range []string{"", "owner-ext"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/kb/chats/imessage:fenced-chat/days/"+day, nil)
		if ext != "" {
			req.Header.Set(assistantwire.RoleHeader, roleExtension)
			req.Header.Set(assistantwire.ExtensionHeader, ext)
		}
		rec := httptest.NewRecorder()
		serveHTTP(s, rec, req)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "fenced-day-secret-token") {
			t.Fatalf("fenced HTTP day (ext=%q): status=%d body=%s", ext, rec.Code, rec.Body.String())
		}
	}

	// Unfenced normal chat remains readable across both RPCs.
	for _, ext := range []string{"", "owner-ext", "plain-ext"} {
		for _, method := range []string{assistantwire.MethodKBDay, assistantwire.MethodKBExtensionDay} {
			out, err := callRPC(ext, method, visibleReq)
			if err != nil {
				t.Fatalf("visible %s (ext=%q): %v", method, ext, err)
			}
			raw, _ := json.Marshal(out)
			if !strings.Contains(string(raw), "visible-day-normal-token") {
				t.Fatalf("visible %s (ext=%q) missing message: %s", method, ext, raw)
			}
		}
	}

	// Unfenced sensitive chat retains exact sensitivity grant semantics.
	if out, err := callRPC("finance-ext", assistantwire.MethodKBDay, sensFinReq); err != nil {
		t.Fatalf("finance-ext kb.day on finance chat: %v", err)
	} else if raw, _ := json.Marshal(out); !strings.Contains(string(raw), "finance-day-secret-token") {
		t.Fatalf("finance-ext missing finance chat message: %s", raw)
	}
	if _, err := callRPC("plain-ext", assistantwire.MethodKBDay, sensFinReq); !isNotFound(err) {
		t.Fatalf("plain-ext kb.day on finance chat: err=%v, want not_found", err)
	}
}

func TestKBGetBatchRespectsArchiveFence(t *testing.T) {
	ctx := t.Context()
	st := newKBStore()
	f := newFakeHub()
	f.grants = map[string]DocGrant{
		"owner-ext":   docGrant{owner: true},
		"finance-ext": docGrant{categories: []string{"finance"}},
		"plain-ext":   docGrant{},
	}
	s := kbServiceOn(t, f, st, t.TempDir(), nil)
	e := kbEng(t, s)

	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	if err := e.Store.PutChat(&kb.Chat{
		ID: "imessage:fenced-chat", Name: "Fenced Chat", Kind: "dm", Source: "imessage", Connector: "imessage", LastAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	docs := []*kb.Item{
		{ID: "doc-visible", Kind: kb.KindDoc, Source: "lark", Title: "Visible Doc", Revision: 3, Content: "visible-body-token", At: now, Seen: now},
		{ID: "doc-sens-fin", Kind: kb.KindDoc, Source: "lark", Title: "Finance Doc", Revision: 4, Content: "finance-body-token", Sensitive: true, Category: "finance", At: now, Seen: now},
		{ID: "doc-sens-health", Kind: kb.KindDoc, Source: "lark", Title: "Health Doc", Revision: 5, Content: "health-body-token", Sensitive: true, Category: "health", At: now, Seen: now},
		{ID: "doc-fenced", Kind: kb.KindDoc, Source: "imessage", Title: "Fenced Secret Title", Revision: 7, Content: "fenced-body-token", At: now, Seen: now},
		{ID: "doc-fenced-chat", Kind: kb.KindDoc, Where: "imessage:fenced-chat", Title: "Chat Linked Fenced Title", Revision: 9, Content: "chat-linked-body-token", At: now, Seen: now},
		{ID: "doc-fenced-large", Kind: kb.KindDoc, Source: "imessage", Title: "Oversized Fenced Title", Revision: 11, Content: strings.Repeat("Z", 1200<<10), At: now, Seen: now},
		{ID: "doc-fenced-stub", Kind: kb.KindDoc, Source: "imessage", URL: "https://example.com/fenced-stub", At: now, Seen: now},
		{ID: "doc-visible-stub", Kind: kb.KindDoc, Source: "lark", URL: "https://example.com/visible-stub", At: now, Seen: now},
	}
	for _, it := range docs {
		if err := e.Store.PutItem(it); err != nil {
			t.Fatal(err)
		}
	}

	callBatch := func(ext string, includeBody bool) assistantwire.KBGetResult {
		t.Helper()
		c := ctx
		if ext != "" {
			c = assistantwire.WithEntriesReader(c, ext)
		}
		rawReq, _ := json.Marshal(assistantwire.KBGetParams{
			Kind: kb.KindDoc,
			IDs: []assistantwire.KBDocID{
				"doc-visible",
				"doc-sens-fin",
				"doc-sens-health",
				"doc-fenced",
				"doc-fenced-chat",
				"doc-fenced-large",
				"doc-missing",
			},
			IncludeBody: includeBody,
		})
		out, ok, err := s.Request(c, assistantwire.MethodKBGet, rawReq)
		if !ok || err != nil {
			t.Fatalf("kb.get batch (ext=%q, body=%v): ok=%v err=%v", ext, includeBody, ok, err)
		}
		return out.(assistantwire.KBGetResult)
	}

	// Pre-warm both Store.itemMeta and extension read cache before activating ArchiveFence.
	for _, includeBody := range []bool{false, true} {
		pre := callBatch("owner-ext", includeBody)
		if pre.Documents[3].Status != "ok" || pre.Documents[3].Title != "Fenced Secret Title" || pre.Documents[3].Revision != 7 {
			t.Fatalf("pre-fence doc-fenced (body=%v) = %+v", includeBody, pre.Documents[3])
		}
	}

	// Activate ArchiveFence for imessage.
	if _, err := memorypurge.Accept(ctx, st, "purge-imessage-docs", assistantwire.PurgeSelector{Source: "imessage"}, nil); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		ext      string
		wantFin  string
		wantHlth string
	}{
		{"", "not_found", "not_found"},
		{"owner-ext", "ok", "ok"},
		{"finance-ext", "ok", "not_found"},
		{"plain-ext", "not_found", "not_found"},
	} {
		for _, includeBody := range []bool{false, true} {
			got := callBatch(tc.ext, includeBody)
			wantStatuses := []string{"ok", tc.wantFin, tc.wantHlth, "not_found", "not_found", "not_found", "not_found"}
			if len(got.Documents) != len(wantStatuses) {
				t.Fatalf("ext=%q body=%v: got %d docs, want %d", tc.ext, includeBody, len(got.Documents), len(wantStatuses))
			}
			for i, wantStatus := range wantStatuses {
				row := got.Documents[i]
				if string(row.Status) != wantStatus {
					t.Fatalf("ext=%q body=%v row[%d] (%s): status=%q title=%q rev=%d, want %q",
						tc.ext, includeBody, i, row.ID, row.Status, row.Title, row.Revision, wantStatus)
				}
				if wantStatus == "not_found" && (row.Title != "" || row.Revision != 0 || row.Body != "") {
					t.Fatalf("ext=%q body=%v row[%d] (%s): leaked metadata/body: %+v", tc.ext, includeBody, i, row.ID, row)
				}
			}
			if got.Documents[0].Title != "Visible Doc" || got.Documents[0].Revision != 3 {
				t.Fatalf("ext=%q body=%v visible doc corrupted: %+v", tc.ext, includeBody, got.Documents[0])
			}
			if includeBody && got.Documents[0].Body != "visible-body-token" {
				t.Fatalf("ext=%q body=%v visible doc body = %q", tc.ext, includeBody, got.Documents[0].Body)
			}
			raw, _ := json.Marshal(got)
			for _, forbidden := range []string{
				"Fenced Secret Title", "fenced-body-token",
				"Chat Linked Fenced Title", "chat-linked-body-token",
				"Oversized Fenced Title",
			} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatalf("ext=%q body=%v response leaked %q: %s", tc.ext, includeBody, forbidden, raw)
				}
			}
		}
	}

	// Homologous bodyless RPCs must also hide fenced stubs.
	out, ok, err := s.Request(ctx, assistantwire.MethodKBBodylessItems, json.RawMessage(`{"kinds":["docs"]}`))
	if !ok || err != nil {
		t.Fatalf("kb.bodyless_items: ok=%v err=%v", ok, err)
	}
	rawBodyless, _ := json.Marshal(out)
	if strings.Contains(string(rawBodyless), "doc-fenced-stub") || !strings.Contains(string(rawBodyless), "doc-visible-stub") {
		t.Fatalf("kb.bodyless_items = %s", rawBodyless)
	}
	listOut, ok, err := s.Request(ctx, assistantwire.MethodKBList, json.RawMessage(`{"kind":"docs","bodyless_only":true}`))
	if !ok || err != nil {
		t.Fatalf("kb.list bodyless_only: ok=%v err=%v", ok, err)
	}
	rawList, _ := json.Marshal(listOut)
	if strings.Contains(string(rawList), "doc-fenced-stub") || !strings.Contains(string(rawList), "doc-visible-stub") {
		t.Fatalf("kb.list bodyless_only = %s", rawList)
	}
}

func TestPropertyKBRPCArchiveFenceIsolation(t *testing.T) {
	ctx := t.Context()
	st := newKBStore()
	f := rootDayHub()
	f.grants = map[string]DocGrant{
		"owner-ext":   docGrant{owner: true},
		"finance-ext": docGrant{categories: []string{"finance"}},
		"health-ext":  docGrant{categories: []string{"health"}},
		"plain-ext":   docGrant{},
	}
	s := kbServiceOn(t, f, st, t.TempDir(), nil)
	e := kbEng(t, s)

	var activeFence []kb.ArchiveExclusion
	e.ArchiveFence = func() []kb.ArchiveExclusion { return activeFence }

	sources := []string{"alpha", "beta", "gamma", "delta"}
	categories := []string{"", "finance", "health"}
	readers := []string{"", "owner-ext", "finance-ext", "health-ext", "plain-ext"}
	day := "2026-04-05"
	at := time.Date(2026, 4, 5, 11, 0, 0, 0, e.Store.Zone())

	isNotFound := func(err error) bool {
		var re *rpc.Error
		return errors.As(err, &re) && re.Code == "not_found"
	}

	var (
		iter               int
		fencedBatchBlocked int
		visibleBatchOK     int
		sensBatchBlocked   int
		fencedDayBlocked   int
		visibleDayOK       int
		sensDayBlocked     int
	)

	check := func(rt *rapid.T, anchors []string) {
		iter++
		activeFence = nil

		fencedSources := make(map[string]bool)
		var fence []kb.ArchiveExclusion
		for _, src := range sources {
			fenced := rapid.Bool().Draw(rt, "fence_"+src)
			if len(anchors) != 0 && (src == anchors[0] || src == anchors[1]) {
				fenced = src == anchors[0]
			}
			if fenced {
				fencedSources[src] = true
				fence = append(fence, kb.ExcludeArchive(src, nil))
			}
		}

		reader := rapid.SampledFrom(readers).Draw(rt, "reader")
		if len(anchors) != 0 {
			reader = "plain-ext"
		}
		var grant DocGrant
		if reader != "" {
			grant = f.grants[reader]
		}
		sensHiddenFor := func(sensitive bool, category string) bool {
			if !kb.DocSensitive(sensitive, category) {
				return false
			}
			return grant == nil || grant.Hides(sensitive, category)
		}

		// Seed chats for this iteration and remove their directories on return to bound disk footprint.
		numChats := rapid.IntRange(2, 4).Draw(rt, "num_chats")
		if len(anchors) != 0 {
			numChats = max(numChats, 3)
		}
		type chatSpec struct {
			id         string
			token      string
			fenced     bool
			sensHidden bool
		}
		chats := make([]chatSpec, 0, numChats)
		for i := range numChats {
			src := rapid.SampledFrom(sources).Draw(rt, fmt.Sprintf("chat_%d_src", i))
			cat := rapid.SampledFrom(categories).Draw(rt, fmt.Sprintf("chat_%d_cat", i))
			if len(anchors) != 0 && i < 3 {
				src, cat = anchors[min(i, 1)], ""
				if i == 2 {
					cat = "finance"
				}
			}
			id := fmt.Sprintf("%s:p-%d-%d", src, iter, i)
			tok := fmt.Sprintf("day-tok-%d-%d-%s", iter, i, src)
			c := &kb.Chat{ID: id, Name: "Chat " + id, Kind: "dm", Source: src, Connector: src, LastAt: at}
			if cat != "" {
				c.Tagging.SensitiveCategories = []string{cat}
			}
			if err := e.Store.PutChat(c); err != nil {
				rt.Fatal(err)
			}
			if err := e.Store.AppendMessages(c, []kb.Line{{At: at, Sender: "User", Text: tok}}); err != nil {
				rt.Fatal(err)
			}
			defer os.RemoveAll(filepath.Join(e.Store.Dir, kb.KindChat, kb.SafeID(id)))
			sens, normCat := kb.SensitivityOfTagging(c.Tagging)
			chats = append(chats, chatSpec{
				id:         id,
				token:      tok,
				fenced:     fencedSources[src],
				sensHidden: sensHiddenFor(sens, normCat),
			})
		}

		// Seed docs for this iteration and remove their files on return.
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
		queryIDs := make([]assistantwire.KBDocID, 0, numDocs+1)
		for i := range numDocs {
			id := fmt.Sprintf("pdoc-%d-%d", iter, i)
			title := fmt.Sprintf("PTitle-%d-%d", iter, i)
			body := fmt.Sprintf("PBody-%d-%d", iter, i)
			rev := int64(i + 1)
			cat := rapid.SampledFrom(categories).Draw(rt, fmt.Sprintf("doc_%d_cat", i))
			untypedSens := cat == "" && rapid.Bool().Draw(rt, fmt.Sprintf("doc_%d_untyped", i))
			linkChat := rapid.Bool().Draw(rt, fmt.Sprintf("doc_%d_link_chat", i))

			it := &kb.Item{
				ID:        id,
				Kind:      kb.KindDoc,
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
				idx := rapid.IntRange(0, len(chats)-1).Draw(rt, fmt.Sprintf("doc_%d_chat", i))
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
			if err := e.Store.PutItem(it); err != nil {
				rt.Fatal(err)
			}
			defer os.Remove(filepath.Join(e.Store.Dir, kb.KindDoc, kb.SafeID(id)+".json"))
			sens, normCat := kb.SensitivityOfItem(it)
			docs = append(docs, docSpec{
				id:         id,
				title:      title,
				body:       body,
				rev:        rev,
				fenced:     isFenced,
				sensHidden: sensHiddenFor(sens, normCat),
			})
			queryIDs = append(queryIDs, assistantwire.KBDocID(id))
		}
		queryIDs = append(queryIDs, assistantwire.KBDocID(fmt.Sprintf("pmissing-%d", iter)))

		reqCtx := ctx
		if reader != "" {
			reqCtx = assistantwire.WithEntriesReader(ctx, reader)
		}
		includeBody := rapid.Bool().Draw(rt, "include_body")
		batchReq, _ := json.Marshal(assistantwire.KBGetParams{
			Kind:        kb.KindDoc,
			IDs:         queryIDs,
			IncludeBody: includeBody,
		})

		// Optionally pre-warm extension read cache before activating ArchiveFence.
		if rapid.Bool().Draw(rt, "prewarm_cache") {
			if _, ok, err := s.Request(reqCtx, assistantwire.MethodKBGet, batchReq); !ok || err != nil {
				rt.Fatalf("prewarm kb.get: ok=%v err=%v", ok, err)
			}
			warmDayReq, _ := json.Marshal(assistantwire.KBDayParams{ID: assistantwire.KBEntityID(chats[0].id), Day: day})
			_, _, _ = s.Request(reqCtx, assistantwire.MethodKBDay, warmDayReq)
		}

		// Activate ArchiveFence.
		activeFence = fence

		// 1. Check kb.get batch RPC.
		out, ok, err := s.Request(reqCtx, assistantwire.MethodKBGet, batchReq)
		if !ok || err != nil {
			rt.Fatalf("kb.get batch (reader=%q): ok=%v err=%v", reader, ok, err)
		}
		got := out.(assistantwire.KBGetResult)
		rawBatch, _ := json.Marshal(got)
		rawBatchStr := string(rawBatch)
		if len(got.Documents) != len(queryIDs) {
			rt.Fatalf("batch len=%d, want %d", len(got.Documents), len(queryIDs))
		}
		for i, d := range docs {
			row := got.Documents[i]
			if d.fenced {
				fencedBatchBlocked++
				if row.Status != "not_found" || row.Title != "" || row.Revision != 0 || row.Body != "" {
					rt.Fatalf("fenced doc %s (reader=%q) leaked: %+v", d.id, reader, row)
				}
				if strings.Contains(rawBatchStr, d.title) || strings.Contains(rawBatchStr, d.body) {
					rt.Fatalf("fenced doc %s leaked token in batch JSON: %s", d.id, rawBatchStr)
				}
			} else if d.sensHidden {
				sensBatchBlocked++
				if row.Status != "not_found" || row.Title != "" || row.Revision != 0 || row.Body != "" {
					rt.Fatalf("sensitive doc %s (reader=%q) leaked: %+v", d.id, reader, row)
				}
			} else {
				visibleBatchOK++
				if row.Status != "ok" || row.Title != d.title || row.Revision != d.rev {
					rt.Fatalf("visible doc %s (reader=%q) got %+v", d.id, reader, row)
				}
				if includeBody && row.Body != d.body {
					rt.Fatalf("visible doc %s body=%q, want %q", d.id, row.Body, d.body)
				}
			}
		}
		if m := got.Documents[len(docs)]; m.Status != "not_found" || m.Title != "" || m.Revision != 0 || m.Body != "" {
			rt.Fatalf("missing doc row = %+v", m)
		}

		// 2. Check kb.day and kb.extension_day RPCs.
		for _, c := range chats {
			dayReq, _ := json.Marshal(assistantwire.KBDayParams{ID: assistantwire.KBEntityID(c.id), Day: day})
			for _, method := range []string{assistantwire.MethodKBDay, assistantwire.MethodKBExtensionDay} {
				dayOut, handled, dayErr := s.Request(reqCtx, method, dayReq)
				if !handled {
					rt.Fatalf("%s not handled", method)
				}
				if c.fenced {
					fencedDayBlocked++
					if !isNotFound(dayErr) {
						rawDay, _ := json.Marshal(dayOut)
						rt.Fatalf("fenced %s (reader=%q chat=%s): err=%v out=%s, want not_found", method, reader, c.id, dayErr, rawDay)
					}
				} else if c.sensHidden {
					sensDayBlocked++
					if !isNotFound(dayErr) {
						rawDay, _ := json.Marshal(dayOut)
						rt.Fatalf("sensitive %s (reader=%q chat=%s): err=%v out=%s, want not_found", method, reader, c.id, dayErr, rawDay)
					}
				} else {
					visibleDayOK++
					if dayErr != nil {
						rt.Fatalf("visible %s (reader=%q chat=%s): err=%v", method, reader, c.id, dayErr)
					}
					rawDay, _ := json.Marshal(dayOut)
					if !strings.Contains(string(rawDay), c.token) {
						rt.Fatalf("visible %s missing token %q: %s", method, c.token, rawDay)
					}
				}
			}
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		check(rt, nil)
		// Alongside arbitrary grants and fences, cover every visibility outcome in each trial.
		check(rt, rapid.Permutation(sources).Draw(rt, "coverage_sources")[:2])
	})

	minHits := 20
	if testing.Short() {
		minHits = 5
	}
	if iter < minHits || fencedBatchBlocked < minHits || visibleBatchOK < minHits || sensBatchBlocked < minHits ||
		fencedDayBlocked < minHits || visibleDayOK < minHits || sensDayBlocked < minHits {
		t.Fatalf("property test under-exercised (short=%v min=%d): iter=%d fencedBatch=%d visibleBatch=%d sensBatch=%d fencedDay=%d visibleDay=%d sensDay=%d",
			testing.Short(), minHits, iter, fencedBatchBlocked, visibleBatchOK, sensBatchBlocked, fencedDayBlocked, visibleDayOK, sensDayBlocked)
	}
}

func TestDoExtReadRevokesOnConcurrentPurgeDuringCacheHitAndSingleflight(t *testing.T) {
	t.Run("cache_hit_after_purge_commits", func(t *testing.T) {
		ctx := t.Context()
		st := newKBStore()
		f := rootDayHub()
		f.grants = map[string]DocGrant{"owner-ext": docGrant{owner: true}}
		s := kbServiceOn(t, f, st, t.TempDir(), nil)
		e := kbEng(t, s)

		at := time.Date(2026, 1, 2, 12, 0, 0, 0, e.Store.Zone())
		chat := &kb.Chat{ID: "imessage:cache-race-chat", Name: "Cache Race", Kind: "dm", Source: "imessage", Connector: "imessage", LastAt: at}
		if err := e.Store.PutChat(chat); err != nil {
			t.Fatal(err)
		}
		if err := e.Store.AppendMessages(chat, []kb.Line{{At: at, Sender: "Alice", Text: "cached-fenced-secret"}}); err != nil {
			t.Fatal(err)
		}

		// Install nowFn before any cache entry starts an expiry timer; mutate only the guarded hook.
		s.extReads.ttl = time.Hour
		var nowMu sync.Mutex
		var nowHook func() time.Time
		s.extReads.nowFn = func() time.Time {
			nowMu.Lock()
			fn := nowHook
			nowMu.Unlock()
			if fn != nil {
				return fn()
			}
			return time.Now()
		}

		extCtx := assistantwire.WithEntriesReader(ctx, "owner-ext")
		req := json.RawMessage(`{"id":"imessage:cache-race-chat","day":"2026-01-02"}`)

		// Pre-warm extension read cache while unfenced.
		out, ok, err := s.Request(extCtx, assistantwire.MethodKBDay, req)
		if !ok || err != nil {
			t.Fatalf("prewarm kb.day: ok=%v err=%v", ok, err)
		}
		raw, _ := json.Marshal(out)
		if !strings.Contains(string(raw), "cached-fenced-secret") {
			t.Fatalf("prewarm missing secret: %s", raw)
		}

		// Commit a purge right after doExtRead samples the pre-cache fence check (inside r.now before r.get).
		var once sync.Once
		now := time.Date(2026, 1, 2, 12, 1, 0, 0, time.UTC)
		nowMu.Lock()
		nowHook = func() time.Time {
			once.Do(func() {
				if _, accErr := memorypurge.Accept(ctx, st, "purge-cache-hit-race", assistantwire.PurgeSelector{Source: "imessage"}, nil); accErr != nil {
					t.Errorf("memorypurge.Accept: %v", accErr)
				}
			})
			return now
		}
		nowMu.Unlock()

		racedOut, handled, racedErr := s.Request(extCtx, assistantwire.MethodKBDay, req)
		if !handled || !errors.Is(racedErr, memorypurge.ErrRevoked) {
			racedRaw, _ := json.Marshal(racedOut)
			t.Fatalf("raced cache hit: handled=%v err=%v out=%s, want ErrRevoked", handled, racedErr, racedRaw)
		}
		if racedOut != nil {
			t.Fatalf("raced cache hit returned non-nil result: %+v", racedOut)
		}

		// Subsequent call must observe the active fence and return not_found.
		nowMu.Lock()
		nowHook = nil
		nowMu.Unlock()
		afterOut, handled, afterErr := s.Request(extCtx, assistantwire.MethodKBDay, req)
		var re *rpc.Error
		if !handled || !errors.As(afterErr, &re) || re.Code != "not_found" {
			afterRaw, _ := json.Marshal(afterOut)
			t.Fatalf("post-purge kb.day: handled=%v err=%v out=%s, want not_found", handled, afterErr, afterRaw)
		}
	})

	t.Run("singleflight_leader_and_follower_during_purge", func(t *testing.T) {
		ctx := t.Context()
		st := newKBStore()
		f := newFakeHub()
		f.grants = map[string]DocGrant{"owner-ext": docGrant{owner: true}}
		s := kbServiceOn(t, f, st, t.TempDir(), nil)
		e := kbEng(t, s)

		extCtx := assistantwire.WithEntriesReader(ctx, "owner-ext")
		started := make(chan struct{})
		release := make(chan struct{})
		joined := make(chan struct{}, 1)
		s.extReads.onJoinFlight = func() {
			joined <- struct{}{}
		}
		t.Cleanup(func() { s.extReads.onJoinFlight = nil })

		run := func(context.Context, DocGrant) (*assistantwire.KBDayResult, error) {
			close(started)
			<-release
			return &assistantwire.KBDayResult{
				Day:      "2026-01-02",
				Messages: []kb.DayMessage{{N: 1, Text: "09:00 Alice: in-flight-secret"}},
			}, nil
		}

		var leaderRes *assistantwire.KBDayResult
		var leaderErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			leaderRes, leaderErr = doExtRead(s, extCtx, e, "synthetic.day", "id=imessage:sf|d=2026-01-02", cloneKBDayResult, costKBDayResult, run)
		}()
		<-started

		var followerRes *assistantwire.KBDayResult
		var followerErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			followerRes, followerErr = doExtRead(s, extCtx, e, "synthetic.day", "id=imessage:sf|d=2026-01-02", cloneKBDayResult, costKBDayResult, run)
		}()
		<-joined

		// Commit purge while both leader and follower are in singleflight.
		intent, err := memorypurge.Accept(ctx, st, "purge-sf-race", assistantwire.PurgeSelector{Source: "imessage"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		close(release)
		wg.Wait()

		if !errors.Is(leaderErr, memorypurge.ErrRevoked) || leaderRes != nil {
			t.Fatalf("leader = res:%+v err:%v, want nil and ErrRevoked", leaderRes, leaderErr)
		}
		if !errors.Is(followerErr, memorypurge.ErrRevoked) || followerRes != nil {
			t.Fatalf("follower = res:%+v err:%v, want nil and ErrRevoked", followerRes, followerErr)
		}

		// Even after the purge archive step settles, the revoked result must not have polluted the cache.
		if _, err := memorypurge.ArchiveDone(ctx, st, intent.Tombstone, assistantwire.KBForgotten{}); err != nil {
			t.Fatal(err)
		}
		var freshCalls atomic.Int32
		freshRes, freshErr := doExtRead(s, extCtx, e, "synthetic.day", "id=imessage:sf|d=2026-01-02", cloneKBDayResult, costKBDayResult, func(context.Context, DocGrant) (*assistantwire.KBDayResult, error) {
			freshCalls.Add(1)
			return &assistantwire.KBDayResult{Day: "2026-01-02", Messages: []kb.DayMessage{}}, nil
		})
		if freshErr != nil || freshRes == nil || freshCalls.Load() != 1 || len(freshRes.Messages) != 0 {
			t.Fatalf("post-settle read = calls:%d res:%+v err:%v, want fresh miss with empty messages", freshCalls.Load(), freshRes, freshErr)
		}
	})

	t.Run("singleflight_follower_revoked_when_purge_commits_after_leader_finishes", func(t *testing.T) {
		ctx := t.Context()
		st := newKBStore()
		f := newFakeHub()
		f.grants = map[string]DocGrant{"owner-ext": docGrant{owner: true}}
		s := kbServiceOn(t, f, st, t.TempDir(), nil)
		e := kbEng(t, s)

		extCtx := assistantwire.WithEntriesReader(ctx, "owner-ext")
		started := make(chan struct{})
		release := make(chan struct{})
		leaderDone := make(chan struct{})

		s.extReads.onJoinFlight = func() {
			// Let the leader complete cleanly and populate flight.value + cache BEFORE the purge commits,
			// then commit the purge before the follower receives the coalesced result.
			close(release)
			<-leaderDone
			if _, err := memorypurge.Accept(ctx, st, "purge-after-leader", assistantwire.PurgeSelector{Source: "imessage"}, nil); err != nil {
				t.Errorf("memorypurge.Accept: %v", err)
			}
		}
		t.Cleanup(func() { s.extReads.onJoinFlight = nil })

		run := func(context.Context, DocGrant) (*assistantwire.KBDayResult, error) {
			close(started)
			<-release
			return &assistantwire.KBDayResult{
				Day:      "2026-01-02",
				Messages: []kb.DayMessage{{N: 1, Text: "09:00 Alice: pre-purge-leader-secret"}},
			}, nil
		}

		go func() {
			defer close(leaderDone)
			_, _ = doExtRead(s, extCtx, e, "synthetic.day", "id=imessage:sf2|d=2026-01-02", cloneKBDayResult, costKBDayResult, run)
		}()
		<-started

		followerRes, followerErr := doExtRead(s, extCtx, e, "synthetic.day", "id=imessage:sf2|d=2026-01-02", cloneKBDayResult, costKBDayResult, run)
		if !errors.Is(followerErr, memorypurge.ErrRevoked) || followerRes != nil {
			t.Fatalf("follower after post-leader purge = res:%+v err:%v, want nil and ErrRevoked", followerRes, followerErr)
		}
	})
}

func TestPropertyExtReadCacheAndPurgeRevisionInvariants(t *testing.T) {
	ctx := t.Context()
	st := newKBStore()
	f := rootDayHub()
	f.grants = map[string]DocGrant{
		"owner-ext": docGrant{owner: true},
		"plain-ext": docGrant{},
	}
	s := kbServiceOn(t, f, st, t.TempDir(), nil)
	e := kbEng(t, s)

	sources := []string{"alpha", "beta", "gamma", "delta"}
	readers := []string{"owner-ext", "plain-ext"}
	day := "2026-05-06"
	at := time.Date(2026, 5, 6, 14, 0, 0, 0, e.Store.Zone())

	isNotFound := func(err error) bool {
		var re *rpc.Error
		return errors.As(err, &re) && re.Code == "not_found"
	}

	s.extReads.ttl = time.Hour
	var (
		hookMu   sync.Mutex
		nowHook  func() time.Time
		joinHook func()
	)
	s.extReads.nowFn = func() time.Time {
		hookMu.Lock()
		fn := nowHook
		hookMu.Unlock()
		if fn != nil {
			return fn()
		}
		return time.Now()
	}
	s.extReads.onJoinFlight = func() {
		hookMu.Lock()
		fn := joinHook
		hookMu.Unlock()
		if fn != nil {
			fn()
		}
	}
	setNowHook := func(fn func() time.Time) {
		hookMu.Lock()
		nowHook = fn
		hookMu.Unlock()
	}
	setJoinHook := func(fn func()) {
		hookMu.Lock()
		joinHook = fn
		hookMu.Unlock()
	}

	var (
		iter                int
		cacheHitRevoked     int
		sfDuringRevoked     int
		sfPostLeaderRevoked int
		steadyFencedBlocked int
		visibleAllowed      int
		postSettleFresh     int
	)

	rapid.Check(t, func(rt *rapid.T) {
		iter++
		setNowHook(nil)
		setJoinHook(nil)

		fencedIdx := rapid.IntRange(0, len(sources)-1).Draw(rt, "fenced_src_idx")
		visibleIdx := (fencedIdx + rapid.IntRange(1, len(sources)-1).Draw(rt, "vis_offset")) % len(sources)
		fencedSrc := sources[fencedIdx]
		visibleSrc := sources[visibleIdx]
		reader := rapid.SampledFrom(readers).Draw(rt, "reader")

		fencedChatID := fmt.Sprintf("%s:prop-chat-%d", fencedSrc, iter)
		visibleChatID := fmt.Sprintf("%s:prop-chat-%d", visibleSrc, iter)
		fencedToken := fmt.Sprintf("fenced-msg-%d-%s", iter, fencedSrc)
		visibleToken := fmt.Sprintf("visible-msg-%d-%s", iter, visibleSrc)

		for _, spec := range []struct {
			id, src, tok string
		}{
			{fencedChatID, fencedSrc, fencedToken},
			{visibleChatID, visibleSrc, visibleToken},
		} {
			c := &kb.Chat{ID: spec.id, Name: "Chat " + spec.id, Kind: "dm", Source: spec.src, Connector: spec.src, LastAt: at}
			if err := e.Store.PutChat(c); err != nil {
				rt.Fatal(err)
			}
			if err := e.Store.AppendMessages(c, []kb.Line{{At: at, Sender: "User", Text: spec.tok}}); err != nil {
				rt.Fatal(err)
			}
			defer os.RemoveAll(filepath.Join(e.Store.Dir, kb.KindChat, kb.SafeID(spec.id)))
		}

		fencedDocID := fmt.Sprintf("prop-fdoc-%d", iter)
		visibleDocID := fmt.Sprintf("prop-vdoc-%d", iter)
		fencedTitle := fmt.Sprintf("FTitle-%d", iter)
		visibleTitle := fmt.Sprintf("VTitle-%d", iter)
		for _, it := range []*kb.Item{
			{ID: fencedDocID, Kind: kb.KindDoc, Source: fencedSrc, Title: fencedTitle, Revision: 2, Content: "fbody-" + fencedDocID, At: at, Seen: at},
			{ID: visibleDocID, Kind: kb.KindDoc, Source: visibleSrc, Title: visibleTitle, Revision: 3, Content: "vbody-" + visibleDocID, At: at, Seen: at},
		} {
			if err := e.Store.PutItem(it); err != nil {
				rt.Fatal(err)
			}
			defer os.Remove(filepath.Join(e.Store.Dir, kb.KindDoc, kb.SafeID(it.ID)+".json"))
		}

		extCtx := assistantwire.WithEntriesReader(ctx, reader)
		fencedDayReq, _ := json.Marshal(assistantwire.KBDayParams{ID: assistantwire.KBEntityID(fencedChatID), Day: day})
		visibleDayReq, _ := json.Marshal(assistantwire.KBDayParams{ID: assistantwire.KBEntityID(visibleChatID), Day: day})
		batchReq, _ := json.Marshal(assistantwire.KBGetParams{
			Kind:        kb.KindDoc,
			IDs:         []assistantwire.KBDocID{assistantwire.KBDocID(fencedDocID), assistantwire.KBDocID(visibleDocID)},
			IncludeBody: rapid.Bool().Draw(rt, "include_body"),
		})

		// 1. Pre-warm extension read cache and verify cache-hit revocation on concurrent purge.
		if _, ok, err := s.Request(extCtx, assistantwire.MethodKBDay, fencedDayReq); !ok || err != nil {
			rt.Fatalf("prewarm fenced kb.day: ok=%v err=%v", ok, err)
		}
		if _, ok, err := s.Request(extCtx, assistantwire.MethodKBGet, batchReq); !ok || err != nil {
			rt.Fatalf("prewarm kb.get batch: ok=%v err=%v", ok, err)
		}

		purgeCacheID := assistantwire.PurgeID(fmt.Sprintf("prop-purge-cache-%d-%s", iter, fencedSrc))
		var intentCache assistantwire.PurgeIntent
		var once sync.Once
		var acceptErr error
		fixedNow := at.UTC().Add(time.Second)
		setNowHook(func() time.Time {
			once.Do(func() {
				intentCache, acceptErr = memorypurge.Accept(ctx, st, purgeCacheID, assistantwire.PurgeSelector{Source: fencedSrc}, nil)
			})
			return fixedNow
		})
		racedMethod := assistantwire.MethodKBDay
		racedReq := fencedDayReq
		if rapid.Bool().Draw(rt, "race_batch") {
			racedMethod = assistantwire.MethodKBGet
			racedReq = batchReq
		}
		racedOut, ok, racedErr := s.Request(extCtx, racedMethod, racedReq)
		setNowHook(nil)
		if acceptErr != nil {
			rt.Fatalf("memorypurge.Accept(cache): %v", acceptErr)
		}
		if !ok || !errors.Is(racedErr, memorypurge.ErrRevoked) || racedOut != nil {
			rt.Fatalf("cache_hit_race (%s): ok=%v out=%+v err=%v, want nil and ErrRevoked", racedMethod, ok, racedOut, racedErr)
		}
		cacheHitRevoked++

		// While fenced, fenced entities must never leak and visible entities must stay accessible.
		if dayOut, ok, dayErr := s.Request(extCtx, assistantwire.MethodKBDay, fencedDayReq); !ok || !isNotFound(dayErr) {
			raw, _ := json.Marshal(dayOut)
			rt.Fatalf("fenced kb.day: ok=%v err=%v out=%s, want not_found", ok, dayErr, raw)
		}
		steadyFencedBlocked++
		if visOut, ok, visErr := s.Request(extCtx, assistantwire.MethodKBDay, visibleDayReq); !ok || visErr != nil {
			rt.Fatalf("visible kb.day: ok=%v err=%v", ok, visErr)
		} else if raw, _ := json.Marshal(visOut); !strings.Contains(string(raw), visibleToken) {
			rt.Fatalf("visible kb.day missing token: %s", raw)
		}
		visibleAllowed++

		batchOut, ok, batchErr := s.Request(extCtx, assistantwire.MethodKBGet, batchReq)
		if !ok || batchErr != nil {
			rt.Fatalf("fenced kb.get batch: ok=%v err=%v", ok, batchErr)
		}
		gotBatch := batchOut.(assistantwire.KBGetResult)
		if gotBatch.Documents[0].Status != "not_found" || gotBatch.Documents[0].Title != "" || gotBatch.Documents[0].Revision != 0 || gotBatch.Documents[0].Body != "" {
			rt.Fatalf("fenced doc leaked in batch: %+v", gotBatch.Documents[0])
		}
		if gotBatch.Documents[1].Status != "ok" || gotBatch.Documents[1].Title != visibleTitle {
			rt.Fatalf("visible doc corrupted in batch: %+v", gotBatch.Documents[1])
		}

		// Settle the first purge and ensure deleted chat never serves a stale pre-purge cache entry.
		if _, err := memorypurge.ArchiveDone(ctx, st, intentCache.Tombstone, assistantwire.KBForgotten{}); err != nil {
			rt.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(e.Store.Dir, kb.KindChat, kb.SafeID(fencedChatID))); err != nil {
			rt.Fatal(err)
		}
		if afterOut, ok, afterErr := s.Request(extCtx, assistantwire.MethodKBDay, fencedDayReq); !ok || !isNotFound(afterErr) {
			raw, _ := json.Marshal(afterOut)
			rt.Fatalf("post-settle deleted chat served stale cache: ok=%v err=%v out=%s", ok, afterErr, raw)
		}
		postSettleFresh++

		// 2. Singleflight leader + follower during concurrent purge.
		{
			sfKey := fmt.Sprintf("sf-during-%d", iter)
			started := make(chan struct{})
			release := make(chan struct{})
			joined := make(chan struct{}, 1)
			setJoinHook(func() { joined <- struct{}{} })
			run := func(context.Context, DocGrant) (*assistantwire.KBDayResult, error) {
				close(started)
				<-release
				return &assistantwire.KBDayResult{Day: day, Messages: []kb.DayMessage{{N: 1, Text: fencedToken}}}, nil
			}
			var lRes, fRes *assistantwire.KBDayResult
			var lErr, fErr error
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				lRes, lErr = doExtRead(s, extCtx, e, "synthetic.prop", sfKey, cloneKBDayResult, costKBDayResult, run)
			}()
			<-started
			go func() {
				defer wg.Done()
				fRes, fErr = doExtRead(s, extCtx, e, "synthetic.prop", sfKey, cloneKBDayResult, costKBDayResult, run)
			}()
			<-joined
			purgeSF1 := assistantwire.PurgeID(fmt.Sprintf("prop-purge-sf1-%d-%s", iter, fencedSrc))
			intentSF1, err := memorypurge.Accept(ctx, st, purgeSF1, assistantwire.PurgeSelector{Source: fencedSrc}, nil)
			if err != nil {
				rt.Fatal(err)
			}
			close(release)
			wg.Wait()
			setJoinHook(nil)
			if !errors.Is(lErr, memorypurge.ErrRevoked) || lRes != nil || !errors.Is(fErr, memorypurge.ErrRevoked) || fRes != nil {
				rt.Fatalf("singleflight_during_purge: leader=(%+v,%v) follower=(%+v,%v)", lRes, lErr, fRes, fErr)
			}
			sfDuringRevoked++
			if _, err := memorypurge.ArchiveDone(ctx, st, intentSF1.Tombstone, assistantwire.KBForgotten{}); err != nil {
				rt.Fatal(err)
			}
		}

		// 3. Singleflight follower when purge commits right after leader completes.
		{
			sfKey := fmt.Sprintf("sf-post-%d", iter)
			started := make(chan struct{})
			release := make(chan struct{})
			leaderDone := make(chan struct{})
			var intentSF2 assistantwire.PurgeIntent
			var sf2Err error
			purgeSF2 := assistantwire.PurgeID(fmt.Sprintf("prop-purge-sf2-%d-%s", iter, fencedSrc))
			setJoinHook(func() {
				close(release)
				<-leaderDone
				intentSF2, sf2Err = memorypurge.Accept(ctx, st, purgeSF2, assistantwire.PurgeSelector{Source: fencedSrc}, nil)
			})
			run := func(context.Context, DocGrant) (*assistantwire.KBDayResult, error) {
				close(started)
				<-release
				return &assistantwire.KBDayResult{Day: day, Messages: []kb.DayMessage{{N: 1, Text: fencedToken}}}, nil
			}
			go func() {
				defer close(leaderDone)
				_, _ = doExtRead(s, extCtx, e, "synthetic.prop", sfKey, cloneKBDayResult, costKBDayResult, run)
			}()
			<-started
			fRes, fErr := doExtRead(s, extCtx, e, "synthetic.prop", sfKey, cloneKBDayResult, costKBDayResult, run)
			setJoinHook(nil)
			if sf2Err != nil {
				rt.Fatal(sf2Err)
			}
			if !errors.Is(fErr, memorypurge.ErrRevoked) || fRes != nil {
				rt.Fatalf("singleflight_post_leader_purge: follower=(%+v,%v)", fRes, fErr)
			}
			sfPostLeaderRevoked++
			if _, err := memorypurge.ArchiveDone(ctx, st, intentSF2.Tombstone, assistantwire.KBForgotten{}); err != nil {
				rt.Fatal(err)
			}
		}
	})

	minHits := 20
	if testing.Short() {
		minHits = 5
	}
	if iter < minHits || cacheHitRevoked < minHits || sfDuringRevoked < minHits || sfPostLeaderRevoked < minHits ||
		steadyFencedBlocked < minHits || visibleAllowed < minHits || postSettleFresh < minHits {
		t.Fatalf("property test under-exercised (short=%v min=%d): iter=%d cacheHit=%d sfDuring=%d sfPostLeader=%d steady=%d visible=%d settle=%d",
			testing.Short(), minHits, iter, cacheHitRevoked, sfDuringRevoked, sfPostLeaderRevoked, steadyFencedBlocked, visibleAllowed, postSettleFresh)
	}
}
