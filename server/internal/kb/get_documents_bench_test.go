package kb

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func BenchmarkBatchDocument(b *testing.B) {
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	hideSens := func(s bool, c string) bool { return DocSensitive(s, c) }

	setupEngine := func(b *testing.B, items []*Item, fenced bool) *Engine {
		b.Helper()
		st, err := NewStore(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		for _, it := range items {
			if err := st.PutItem(it); err != nil {
				b.Fatal(err)
			}
		}
		e := &Engine{Store: st}
		if fenced {
			fence := []ArchiveExclusion{ExcludeArchive("imessage", nil)}
			e.ArchiveFence = func() []ArchiveExclusion { return fence }
		}
		return e
	}

	makeBatchItems := func(bodyBytes int) ([]*Item, []assistantwire.KBDocID) {
		body := strings.Repeat("a", bodyBytes)
		items := make([]*Item, 0, 8)
		ids := make([]assistantwire.KBDocID, 0, 8)
		for i := range 4 {
			visID := fmt.Sprintf("bench-vis-%d", i)
			fencedID := fmt.Sprintf("bench-fenced-%d", i)
			items = append(items,
				&Item{ID: visID, Kind: KindDoc, Source: "lark", Title: "Visible " + visID, Revision: 2, Content: body, At: now, Seen: now},
				&Item{ID: fencedID, Kind: KindDoc, Source: "imessage", Title: "Fenced " + fencedID, Revision: 3, Content: body, At: now, Seen: now},
			)
			ids = append(ids, assistantwire.KBDocID(visID), assistantwire.KBDocID(fencedID))
		}
		return items, ids
	}

	b.Run("ColdMetadata", func(b *testing.B) {
		items, ids := makeBatchItems(128 << 10)
		e := setupEngine(b, items, false)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: false}
		paths := make([]string, len(ids))
		for i, id := range ids {
			paths[i] = filepath.Join(e.Store.Dir, KindDoc, SafeID(string(id))+".json")
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			for _, p := range paths {
				e.Store.itemMeta.drop(p)
			}
			b.StartTimer()
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "ok" || got.Documents[1].Status != "ok" {
				b.Fatalf("unexpected cold metadata result: err=%v docs=%d", err, len(got.Documents))
			}
		}
	})

	b.Run("WarmMetadata", func(b *testing.B) {
		items, ids := makeBatchItems(128 << 10)
		e := setupEngine(b, items, false)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: false}
		if _, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "ok" || got.Documents[1].Status != "ok" {
				b.Fatalf("unexpected warm metadata result: err=%v docs=%d", err, len(got.Documents))
			}
		}
	})

	b.Run("FencedMetadataCold", func(b *testing.B) {
		items, ids := makeBatchItems(128 << 10)
		e := setupEngine(b, items, true)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: false}
		paths := make([]string, len(ids))
		for i, id := range ids {
			paths[i] = filepath.Join(e.Store.Dir, KindDoc, SafeID(string(id))+".json")
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			for _, p := range paths {
				e.Store.itemMeta.drop(p)
			}
			b.StartTimer()
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "ok" || got.Documents[1].Status != "not_found" {
				b.Fatalf("unexpected fenced cold metadata result: err=%v docs=%d", err, len(got.Documents))
			}
		}
	})

	b.Run("FencedMetadataWarm", func(b *testing.B) {
		items, ids := makeBatchItems(128 << 10)
		e := setupEngine(b, items, true)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: false}
		if _, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "ok" || got.Documents[1].Status != "not_found" {
				b.Fatalf("unexpected fenced warm metadata result: err=%v docs=%d", err, len(got.Documents))
			}
		}
	})

	b.Run("OversizedFenced", func(b *testing.B) {
		oversized := strings.Repeat("o", documentFileBytes+1024)
		items := []*Item{
			{ID: "bench-over-fenced-1", Kind: KindDoc, Source: "imessage", Title: "Over Fenced 1", Revision: 2, Content: oversized, At: now, Seen: now},
			{ID: "bench-over-fenced-2", Kind: KindDoc, Source: "imessage", Title: "Over Fenced 2", Revision: 3, Content: oversized, At: now, Seen: now},
			{ID: "bench-over-vis-1", Kind: KindDoc, Source: "lark", Title: "Over Vis 1", Revision: 4, Content: oversized, At: now, Seen: now},
			{ID: "bench-over-vis-2", Kind: KindDoc, Source: "lark", Title: "Over Vis 2", Revision: 5, Content: oversized, At: now, Seen: now},
		}
		ids := []assistantwire.KBDocID{"bench-over-fenced-1", "bench-over-fenced-2", "bench-over-vis-1", "bench-over-vis-2"}
		e := setupEngine(b, items, true)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: true}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "not_found" || got.Documents[2].Status != "not_found" {
				b.Fatalf("unexpected oversized result: err=%v", err)
			}
		}
	})

	b.Run("BodyInclusiveFenced", func(b *testing.B) {
		small := strings.Repeat("v", 4<<10)
		largeFenced := strings.Repeat("f", 1500<<10)
		items := []*Item{
			{ID: "bench-body-vis-1", Kind: KindDoc, Source: "lark", Title: "Vis 1", Revision: 2, Content: small, At: now, Seen: now},
			{ID: "bench-body-fenced-1", Kind: KindDoc, Source: "imessage", Title: "Fenced 1", Revision: 3, Content: largeFenced, At: now, Seen: now},
			{ID: "bench-body-vis-2", Kind: KindDoc, Source: "lark", Title: "Vis 2", Revision: 4, Content: small, At: now, Seen: now},
			{ID: "bench-body-fenced-2", Kind: KindDoc, Source: "imessage", Title: "Fenced 2", Revision: 5, Content: largeFenced, At: now, Seen: now},
		}
		ids := []assistantwire.KBDocID{"bench-body-vis-1", "bench-body-fenced-1", "bench-body-vis-2", "bench-body-fenced-2"}
		e := setupEngine(b, items, true)
		params := assistantwire.KBGetParams{Kind: KindDoc, IDs: ids, IncludeBody: true}
		if _, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			got, err := e.Store.GetDocuments(b.Context(), params, hideSens, e.ArchiveHiddenItem)
			if err != nil || len(got.Documents) != len(ids) || got.Documents[0].Status != "ok" || got.Documents[1].Status != "not_found" {
				b.Fatalf("unexpected mixed body result: err=%v", err)
			}
		}
	})
}
