package larksync

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/larksyncwire"
)

func TestLarkSyncRemindsBeforeTheAuthorizationEnds(t *testing.T) {
	w := newServiceWorld(t)
	ctx := context.Background()
	key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_a", "acc", "ref", time.Hour)
	start := w.now()
	remindsOf := func() []map[string]any {
		var out []map[string]any
		for _, p := range w.pushes() {
			if p["collapse_id"] == "lark_sync.reauth."+key {
				out = append(out, p)
			}
		}
		return out
	}
	at := func(days int) {
		w.advance(start.Add(authLasts - time.Duration(days)*24*time.Hour).Sub(w.now()))
		w.svc.remind(ctx)
		w.svc.remind(ctx) // asked twice: still once
	}
	at(20)
	if n := len(remindsOf()); n != 0 {
		t.Fatalf("20 days left: %d reminders", n)
	}
	want := 0
	for _, days := range []int{14, 7, 1} {
		at(days)
		want++
		got := remindsOf()
		if len(got) != want {
			t.Fatalf("%d days left: %d reminders", days, len(got))
		}
		payloads, _ := got[len(got)-1]["payloads"].(map[string]any)
		en, _ := payloads["en"].(map[string]any)
		meta, _ := en["lark_sync"].(map[string]any)
		if meta["binding"] != key || meta["reauth_due_days"] != days {
			t.Fatalf("%d days left: %v", days, en)
		}
		_, view := w.do(t, "GET", "/api/v1/bots/feishu/sync", "")
		if d := view["bindings"].([]any)[0].(map[string]any)["reauth_due_days"]; d != float64(days) {
			t.Fatalf("view: %v days, want %d", d, days)
		}
	}
	if b := w.binding(t, key); !slices.Equal(b.RemindedDays, []int{14, 7, 1}) || b.Health != larksyncwire.HealthOK {
		t.Fatalf("reminded: %+v", b)
	}
	at(0)
	if b := w.binding(t, key); b.Health != larksyncwire.HealthNeedsReauth || len(remindsOf()) != 3 {
		t.Fatalf("ended: %+v, %d reminders", b, len(remindsOf()))
	}
}

// The refresh token's own end rolls forward about a week every time the sync refreshes it: it is not when the owner
// must authorize again, so a refresh token ending in 5 days reminds of nothing. Reminders an older hub counted against
// it (14 and 7 days, sent by mistake) start over against the real end, so the real 14 and 7 days still remind.
func TestLarkSyncRemindsOfTheAuthorizationNotTheRollingRefreshToken(t *testing.T) {
	w := newServiceWorld(t)
	ctx := context.Background()
	key, _ := w.adopt(t, larksyncwire.PrimaryBot, "ou_a", "acc", "ref", time.Hour)
	start := w.now()
	if _, err := w.svc.change(ctx, func(st *syncState) error {
		b := st.binding(key)
		b.RefreshExpiresAt = w.now().Add(5 * 24 * time.Hour)
		b.RemindedDays = []int{14, 7} // what the older hub recorded
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.svc.remind(ctx)
	b := w.binding(t, key)
	if len(b.RemindedDays) != 0 || len(w.pushes()) != 0 || b.Health != larksyncwire.HealthOK || !b.RemindedFor.Equal(start.Add(authLasts)) {
		t.Fatalf("rolling refresh token: reminded %v for %v, %d pushes, health %s", b.RemindedDays, b.RemindedFor, len(w.pushes()), b.Health)
	}
	_, view := w.do(t, "GET", "/api/v1/bots/feishu/sync", "")
	if d := view["bindings"].([]any)[0].(map[string]any)["reauth_due_days"]; d != float64(365) {
		t.Fatalf("view: %v days, want 365", d)
	}
	w.advance(start.Add(authLasts - 14*24*time.Hour).Sub(w.now()))
	w.svc.remind(ctx)
	if b := w.binding(t, key); !slices.Equal(b.RemindedDays, []int{14}) || len(w.pushes()) != 1 {
		t.Fatalf("14 days before the real end: reminded %v, %d pushes", b.RemindedDays, len(w.pushes()))
	}
}
