package usagesource

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// summaryAccounts is a gateway whose account list carries each account's quota_summary, as one that counts the usage
// call as a write sends it to a read-only key.
const summaryAccounts = `{"accounts":[
 {"id":"c1","name":"work codex","provider":"codex","status":"active","schedulable":true,
  "quota_summary":[{"kind":"five_hour","used_ratio":0.29,"resets_at":"2026-11-05T12:00:00Z"},
                   {"kind":"codex_weekly","used_ratio":0.5,"resets_at":"2026-11-09T00:00:00Z"},
                   {"kind":"credits","used_ratio":0.1}]},
 {"id":"a1","name":"claude seat","provider":"claude","status":"cooldown","schedulable":true,
  "quota_summary":[{"kind":"weekly","used_ratio":0.4,"resets_at":"2026-11-08T00:00:00Z"},
                   {"kind":"weekly_fable","used_ratio":1,"resets_at":"2026-11-08T00:00:00Z"},
                   {"kind":"weekly","scoped_model":"Opus","used_ratio":0.7,"resets_at":"2026-11-08T00:00:00Z"}]},
 {"id":"n1","name":"no numbers","provider":"codex","status":"active"},
 {"id":"d1","name":"switched off","provider":"codex","status":"disabled",
  "quota_summary":[{"kind":"five_hour","used_ratio":0.9,"resets_at":"2026-11-05T12:00:00Z"}]}]}`

func TestRelayUsageForbiddenFallsBackToSummary(t *testing.T) {
	var asked int
	g := newGateway(t, summaryAccounts, func([]string) (int, string) {
		asked++
		return 403, `{"error":{"code":"admin_role_forbidden"}}`
	})
	res, err := Fetch(context.Background(), g.cfg(), now)
	if err != nil {
		t.Fatalf("a 403 on the usage call fails the round: %v", err)
	}
	if asked != 1 { // refused once: the remaining batches are not tried
		t.Errorf("usage asked %d times", asked)
	}
	if len(res.Accounts) != 2 || res.Accounts[0].Ref != "a1" || res.Accounts[1].Ref != "c1" {
		t.Fatalf("samples %+v", res.Accounts)
	}
	c1 := res.Accounts[1]
	if c1.Provider != "codex" || c1.Name != "work codex" || c1.Plan != "" || c1.Stale || c1.Problem != "" || !c1.SampledAt.Equal(now) {
		t.Errorf("c1 %+v", c1)
	}
	if len(c1.Windows) != 2 { // credits has no length: not a window
		t.Fatalf("c1 windows %+v", c1.Windows)
	}
	if w := c1.Windows[0]; w.Label != "5h" || w.UsedPercent != 29 || w.ResetsAt == nil || !w.ResetsAt.Equal(time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("5h %+v", w)
	}
	if w := c1.Windows[1]; w.Label != "7d" || w.UsedPercent != 50 || w.Model != "" { // the provider's name is not a model
		t.Errorf("7d %+v", w)
	}
	var a1 []string
	for _, w := range res.Accounts[0].Windows {
		a1 = append(a1, fmt.Sprintf("%s/%s/%g", w.Label, w.Model, w.UsedPercent))
	}
	// weekly_fable is fable's own window: it does not replace the account's 7d
	if fmt.Sprint(a1) != "[7d//40 7d/Opus/70 7d/fable/100]" {
		t.Errorf("a1 windows %v", a1)
	}
	if res.Seen.Accounts != 2 || res.Seen.Windows != 5 || res.Seen.Listed != 4 || res.Seen.Providers["codex"] != 1 || res.Seen.Providers["claude"] != 1 {
		t.Errorf("seen %+v", res.Seen)
	}
	// the inventory has every account, from the same summaries, marked stale (no check time, no plan)
	if !res.Complete || len(res.Inventory) != 4 {
		t.Fatalf("inventory %+v", res.Inventory)
	}
	for _, a := range res.Inventory {
		if a.AccountID == "n1" {
			if len(a.Windows) != 0 {
				t.Errorf("n1 %+v", a)
			}
			continue
		}
		if !a.Stale || a.CheckedAt != nil || a.Plan != "" || len(a.Windows) == 0 {
			t.Errorf("inventory %s: %+v", a.AccountID, a)
		}
	}
}

func TestRelayUsageForbiddenAfterFirstBatch(t *testing.T) {
	// More accounts than one usage call names; the gateway refuses the second call. The first batch keeps its usage
	// reading (with its plan), the rest come from their summaries. x000 is left out of the first (successful) answer:
	// as on the usual path, it is not drawn from its summary.
	accounts := `{"accounts":[`
	for i := 0; i < relayBatch+2; i++ {
		if i > 0 {
			accounts += ","
		}
		accounts += fmt.Sprintf(`{"id":"x%03d","name":"n%03d","provider":"codex","status":"active","quota_summary":[{"kind":"five_hour","used_ratio":0.1}]}`, i, i)
	}
	accounts += `]}`
	calls := 0
	g := newGateway(t, accounts, func(ids []string) (int, string) {
		calls++
		if calls > 1 {
			return 403, `{}`
		}
		out := `{"accounts":[`
		for i, id := range ids {
			if id == "x000" {
				continue
			}
			if i > 1 {
				out += ","
			}
			out += fmt.Sprintf(`{"account_id":%q,"plan_display_name":"Pro","windows":[{"kind":"five_hour","used_ratio":0.6,"checked_at":"2026-11-05T08:30:00Z"}]}`, id)
		}
		return 200, out + `]}`
	})
	res, err := Fetch(context.Background(), g.cfg(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Accounts) != relayBatch+1 || res.Accounts[0].Ref != "x001" {
		t.Fatalf("%d samples, first %q", len(res.Accounts), res.Accounts[0].Ref)
	}
	first, last := res.Accounts[0], res.Accounts[relayBatch]
	if first.Plan != "Pro" || first.Windows[0].UsedPercent != 60 || !first.SampledAt.Equal(time.Date(2026, 11, 5, 8, 30, 0, 0, time.UTC)) {
		t.Errorf("read account %+v", first)
	}
	if last.Plan != "" || last.Windows[0].UsedPercent != 10 || !last.SampledAt.Equal(now) {
		t.Errorf("summary account %+v", last)
	}
	if len(res.Inventory) != relayBatch+2 {
		t.Fatalf("inventory %d", len(res.Inventory))
	}
	inv := map[string]int{}
	for i, a := range res.Inventory {
		inv[a.AccountID] = i
	}
	if a := res.Inventory[inv["x001"]]; a.PlanDisplayName != "Pro" || a.Stale || a.CheckedAt == nil {
		t.Errorf("read account in the inventory %+v", a)
	}
	for _, id := range []string{"x000", fmt.Sprintf("x%03d", relayBatch+1)} {
		if a := res.Inventory[inv[id]]; a.PlanDisplayName != "" || !a.Stale || a.CheckedAt != nil || len(a.Windows) != 1 {
			t.Errorf("summary account %s in the inventory %+v", id, a)
		}
	}
}

func TestRelayUsageReadWinsOverSummary(t *testing.T) {
	// The usual path: the usage call answers, and its numbers (not the list's summary) are what the strip draws.
	g := newGateway(t, summaryAccounts, echoUsage(`{"accounts":[
	 {"account_id":"c1","plan_display_name":"ChatGPT Pro","checked_at":"2026-11-05T08:58:00Z","windows":[
	   {"kind":"five_hour","used_ratio":0.75,"checked_at":"2026-11-05T08:58:00Z"}]}]}`))
	res, err := Fetch(context.Background(), g.cfg(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Accounts) != 1 { // a1 had no answer from the usage call: as before, not drawn from its summary
		t.Fatalf("samples %+v", res.Accounts)
	}
	c1 := res.Accounts[0]
	if c1.Plan != "ChatGPT Pro" || len(c1.Windows) != 1 || c1.Windows[0].UsedPercent != 75 || !c1.SampledAt.Equal(time.Date(2026, 11, 5, 8, 58, 0, 0, time.UTC)) {
		t.Errorf("c1 %+v", c1)
	}
}
