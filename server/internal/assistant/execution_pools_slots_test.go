package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// The default slots write model_config.* records, which decide what runs. A slot is written only when a request
// changes it, onto a provider the hub can call, keeping what the purpose has of its own, and all of it or none.
func TestExecutionPoolSlotsWriteOnlyWhatChanges(t *testing.T) {
	s, f, _ := modelService(t)
	mux := http.Handler(s)
	ctx := context.Background()

	f.devices = []Device{{ID: "m1", Name: "box-1", Online: true, Home: "/home/u1"}}
	if err := s.store().PutSetting(ctx, launchersZshrcKey, map[string][]proto.Launcher{
		"m1": {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
	}); err != nil {
		t.Fatal(err)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}
	// What the owner configured before pools existed: the main chat in plan mode on its own launcher, and two
	// background purposes that differ from each other.
	configured := map[string]ModelBinding{
		"assistant": {Provider: "launcher.claude", Model: "main-model", PermissionMode: proto.ModePlan},
		"kb":        {Provider: "launcher.gw-claude", Model: "m1", Effort: "low"},
		"translate": {Provider: "launcher.gw-claude", Model: "m1", Effort: "high"},
	}
	for id, b := range configured {
		if err := s.store().PutSetting(ctx, modelRecordKey(id), modelRecord{Revision: 1, Binding: b}); err != nil {
			t.Fatal(err)
		}
	}
	untouched := func(when string) {
		t.Helper()
		for id, want := range configured {
			rec, err := s.modelRecord(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Binding != want {
				t.Errorf("%s: model_config.%s = %+v, want it as configured: %+v", when, id, rec.Binding, want)
			}
		}
	}
	for id, body := range map[string]string{
		"coding": `{"kind":"node","spec":{"runtime":"codex","channel":"gw","model":"m1"}}`,
		"review": `{"kind":"node","spec":{"runtime":"claude","channel":"gw","model":"m1"}}`,
		"bg":     `{"kind":"api","spec":{"channel":"gw","model":"m1","effort":"low"}}`,
		"dead":   `{"kind":"api","spec":{"channel":"nothing-serves-this","model":"m1"}}`,
	} {
		if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/"+id, body); code != 200 {
			t.Fatalf("seed pool %s: %d %s", id, code, raw)
		}
	}
	slots := func() proto.ExecutionPoolDefaultSlots {
		t.Helper()
		code, raw := launcherCall(t, mux, "GET", "/api/v1/execution/pools", "")
		if code != 200 {
			t.Fatalf("GET pools = %d %s", code, raw)
		}
		var catalog proto.ExecutionPoolCatalogView
		if err := json.Unmarshal([]byte(raw), &catalog); err != nil {
			t.Fatal(err)
		}
		return catalog.DefaultSlots
	}
	shown := slots()
	if shown.Chat != "coding" || shown.Background == "" || shown.Agent != "coding" {
		t.Fatalf("inferred default_slots = %+v", shown)
	}

	// A client that sends every slot back as it was shown, with the one the owner changed.
	echoed := shown
	echoed.Agent = "review"
	body, err := json.Marshal(echoed)
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", string(body)); code != 200 {
		t.Fatalf("PUT slots = %d %s", code, raw)
	}
	untouched("after changing only the agent slot")
	if rec, err := s.modelRecord(ctx, "agent.new"); err != nil || rec.Binding.Provider != "launcher.gw-claude" || rec.Binding.Model != "m1" {
		t.Errorf("model_config.agent.new = %+v err=%v, want the review pool's launcher", rec.Binding, err)
	}

	// A slot left out keeps its value; one that changes keeps what the purpose has of its own.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"chat":"review"}`); code != 200 {
		t.Fatalf("PUT chat slot = %d %s", code, raw)
	}
	if got := slots(); got.Chat != "review" || got.Agent != "review" || got.Background != shown.Background {
		t.Errorf("default_slots after naming only chat = %+v", got)
	}
	want := ModelBinding{Provider: "launcher.gw-claude", Model: "m1", PermissionMode: proto.ModePlan}
	if rec, err := s.modelRecord(ctx, "assistant"); err != nil || rec.Binding != want {
		t.Errorf("model_config.assistant = %+v err=%v, want %+v", rec.Binding, err, want)
	}
	configured["assistant"] = want

	// A pool that leaves its runtime to each computer still names a launcher its channel keeps for the purpose.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/late", `{"kind":"node","spec":{"channel":"gw","model":"m1"}}`); code != 200 {
		t.Fatalf("seed pool late: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"agent":"late"}`); code != 200 {
		t.Fatalf("PUT a late-bound pool in the agent slot = %d %s", code, raw)
	}
	if rec, err := s.modelRecord(ctx, "agent.new"); err != nil || !strings.HasPrefix(rec.Binding.Provider, "launcher.gw-") {
		t.Errorf("model_config.agent.new = %+v err=%v, want a launcher of channel gw", rec.Binding, err)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"agent":"review"}`); code != 200 {
		t.Fatalf("PUT agent slot back = %d %s", code, raw)
	}

	// A pool that names a launcher puts its slot on that launcher or on nothing: one that is gone refuses the
	// change instead of writing another launcher of the same runtime and channel.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/named", `{"kind":"node","launcher":"gone-launcher","spec":{"model":"m1"}}`); code != 200 {
		t.Fatalf("seed pool named: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"agent":"named"}`); code != 400 {
		t.Fatalf("PUT a pool whose launcher is gone in the agent slot = %d %s, want 400", code, raw)
	}
	if rec, err := s.modelRecord(ctx, "agent.new"); err != nil || rec.Binding.Provider != "launcher.gw-claude" {
		t.Errorf("model_config.agent.new = %+v err=%v after a refused slot, want it on the review pool's launcher", rec.Binding, err)
	}
	// A channel only Codex speaks to (Responses, no direct API) is nothing the hub can call for a background purpose.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/rsp", `{"base_url":"https://rsp.example.com","api_key":"`+fakeKey+`",
		"endpoints":["openai_responses"],"models":[{"canonical":"m1"}]}`); code != 200 {
		t.Fatalf("seed channel rsp: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/rsp-api", `{"kind":"api","spec":{"channel":"rsp","model":"m1"}}`); code != 200 {
		t.Fatalf("seed pool rsp-api: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"background":"rsp-api"}`); code != 400 {
		t.Fatalf("PUT a Responses-only channel's pool in the background slot = %d %s, want 400", code, raw)
	}
	untouched("after a slot the hub cannot call")

	// A pool nothing callable serves refuses the slot, and nothing of the change is kept.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"agent":"coding","background":"dead"}`); code != 400 {
		t.Fatalf("PUT a background pool nothing serves = %d %s, want 400", code, raw)
	}
	untouched("after a refused change")
	if got := slots(); got.Agent != "review" || got.Background != shown.Background {
		t.Errorf("default_slots after a refused change = %+v", got)
	}

	// The background slot puts every background purpose on a provider the hub can call.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"background":"bg"}`); code != 200 {
		t.Fatalf("PUT background slot = %d %s", code, raw)
	}
	for _, id := range legacyAPIPurposes {
		b, err := s.resolveModel(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(b.Provider, "launcher.") || b.Model != "m1" {
			t.Errorf("model_config.%s = %+v, want a launcher of channel gw on m1", id, b)
		}
		if _, err := s.apiConfig(ctx, b); err != nil {
			t.Errorf("model_config.%s = %+v cannot be called: %v", id, b, err)
		}
	}
	// The purposes now mirror the slot's pool: none of them comes back as a pool of its own.
	code, raw := launcherCall(t, mux, "GET", "/api/v1/execution/pools", "")
	if code != 200 {
		t.Fatalf("GET pools = %d %s", code, raw)
	}
	if strings.Contains(raw, `"id":"api-`) {
		t.Errorf("purposes that mirror the background slot are listed as pools again: %s", raw)
	}
}

// The path words under /api/v1/execution/pools/ are no pool's id, and a pool sent to the slots' address by mistake
// changes no slot.
func TestExecutionPoolReservedIDs(t *testing.T) {
	_, mux := launcherTestService(t)
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}
	pool := `{"kind":"node","spec":{"runtime":"codex","channel":"gw","model":"m1"}}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/coding", pool); code != 200 {
		t.Fatalf("seed pool: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"chat":"coding"}`); code != 200 {
		t.Fatalf("PUT slots = %d %s", code, raw)
	}
	for _, id := range []string{"rollback", "resolve"} {
		if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/"+id, pool); code != 400 {
			t.Errorf("PUT pool %q = %d %s, want 400", id, code, raw)
		}
	}
	code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", pool)
	if code != 200 || !strings.Contains(raw, `"chat":"coding"`) {
		t.Errorf("a pool sent to the slots' address = %d %s, want the slots unchanged", code, raw)
	}
}

// A candidate's speed and permission mode are held where the pool is saved: a start never meets a value no start takes.
func TestExecutionPoolRejectsUnknownSpeedAndPermissionMode(t *testing.T) {
	_, mux := launcherTestService(t)
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}
	for body, want := range map[string]int{
		`{"spec":{"runtime":"codex","channel":"gw","model":"m1"},"permission_mode":"acceptEdits","speed":"fast"}`: 200,
		`{"spec":{"runtime":"codex","channel":"gw","model":"m1"},"permission_mode":"acceptEdit"}`:                 400,
		`{"spec":{"runtime":"codex","channel":"gw","model":"m1"},"speed":"warp"}`:                                 400,
		`{"candidates":[{"spec":{"runtime":"codex","channel":"gw","model":"m1"}},
			{"spec":{"runtime":"claude","channel":"gw","model":"m1"},"permission_mode":"yolo"}]}`: 400,
	} {
		if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/coding", body); code != want {
			t.Errorf("PUT %s = %d %s, want %d", body, code, raw, want)
		}
	}
}
