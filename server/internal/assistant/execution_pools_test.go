package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestExecutionPoolsLazyAutoMigrationAndMaterialize(t *testing.T) {
	s, mux := launcherTestService(t)
	ctx := context.Background()

	// Seed a shared managed channel so the legacy tier launcher resolves cleanly.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}
	// Seed an active legacy model profile with tiers and aliases, plus a legacy direct-API purpose.
	profiles := modelProfiles{
		Revision: 1,
		Profiles: []ModelProfile{{
			ID:   "performance",
			Name: "Performance",
			Tiers: map[string]ModelTier{
				"core": {
					Launcher:    "gw-claude",
					Model:       "m1",
					Effort:      "high",
					Description: "Core design and implementation",
					Aliases:     []string{"strong"},
				},
				"dev": {
					Launcher:    "gw-codex",
					Model:       "m1",
					Description: "Development and debugging",
					Aliases:     []string{"standard"},
					Candidates: []TierCandidate{
						{Launcher: "gw-codex", Model: "m1"},
						{Launcher: "gw-claude", Model: "m1"},
					},
				},
			},
			UpdatedAt: time.Now().UTC(),
		}},
	}
	if err := s.store().PutSetting(ctx, modelProfilesKey, profiles); err != nil {
		t.Fatal(err)
	}
	if err := s.store().PutSetting(ctx, modelProfileStateKey, modelProfileState{Active: "performance"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store().PutSetting(ctx, "model_config.kb", modelRecord{
		Revision: 1,
		Binding:  ModelBinding{Provider: "gw", Model: "m1", Effort: "low"},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify fresh execution.pools setting is still empty (zero SQL/settings backfill on read).
	var rawPools []json.RawMessage
	if ok, err := s.store().Setting(ctx, execPoolsKey, &rawPools); err != nil || ok || len(rawPools) != 0 {
		t.Fatalf("execution.pools should remain empty before explicit write: ok=%v len=%d err=%v", ok, len(rawPools), err)
	}

	// GET /api/v1/execution/pools lazily synthesizes both legacy tiers and the direct-API purpose.
	code, body := launcherCall(t, mux, "GET", "/api/v1/execution/pools", "")
	if code != 200 {
		t.Fatalf("GET pools = %d %s", code, body)
	}
	var catalog proto.ExecutionPoolCatalogView
	if err := json.Unmarshal([]byte(body), &catalog); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if catalog.Revision != 0 || len(catalog.Pools) != 3 {
		t.Fatalf("catalog = rev %d pools %d (%+v)", catalog.Revision, len(catalog.Pools), catalog.Pools)
	}

	// Lookup by legacy alias ("strong" -> "core") works seamlessly.
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/strong", "")
	if code != 200 {
		t.Fatalf("GET pool by alias = %d %s", code, body)
	}
	var coreView proto.ExecutionPoolView
	if err := json.Unmarshal([]byte(body), &coreView); err != nil {
		t.Fatal(err)
	}
	if coreView.ID != "core" || coreView.Materialized || coreView.Source != proto.PoolSourceLegacyTier ||
		coreView.LegacyRef != "tier:core" || coreView.MemberMode != proto.PoolMembersAutoMatching ||
		coreView.Launcher != "gw-claude" || coreView.Spec.Runtime != "claude" || coreView.Spec.Channel != "gw" {
		t.Fatalf("core view = %+v", coreView)
	}

	// Verify API purpose synthesis.
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/api-kb", "")
	if code != 200 {
		t.Fatalf("GET api-kb = %d %s", code, body)
	}
	var kbView proto.ExecutionPoolView
	if err := json.Unmarshal([]byte(body), &kbView); err != nil {
		t.Fatal(err)
	}
	if kbView.Kind != proto.ExecutionPoolAPI || kbView.Materialized || kbView.Source != proto.PoolSourceLegacyPurpose ||
		kbView.LegacyRef != "purpose:kb" || kbView.Spec.Channel != "gw" || kbView.Spec.Model != "m1" {
		t.Fatalf("kb view = %+v", kbView)
	}

	// Materialize-on-Write: editing "core" saves it to execution.pools without mutating model_profiles.
	saveBody := `{"revision":0,"name":"Core Pool","kind":"node","member_mode":"explicit","machines":["m1","m2"],"spec":{"runtime":"claude","channel":"gw","model":"m1","effort":"high"},"aliases":["strong"],"max_concurrent_tasks":4}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/core", saveBody); code != 200 {
		t.Fatalf("materialize core = %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/core", "")
	if code != 200 {
		t.Fatalf("GET materialized core = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &coreView); err != nil {
		t.Fatal(err)
	}
	if !coreView.Materialized || coreView.Source != proto.PoolSourceExplicit || coreView.LegacyRef != "tier:core" ||
		coreView.MaxConcurrentTasks != 4 || coreView.AvailableSlots != 4 || !slices.Equal(coreView.Machines, []string{"m1", "m2"}) {
		t.Fatalf("materialized core = %+v", coreView)
	}

	// Legacy model_profiles record is untouched.
	afterProfiles, ok, err := s.readModelProfiles(ctx)
	if err != nil || !ok || afterProfiles.Profiles[0].Tiers["core"].Launcher != "gw-claude" {
		t.Fatalf("legacy model_profiles changed: ok=%v err=%v %+v", ok, err, afterProfiles)
	}

	// Stale revision is rejected with 409 Conflict.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/core", saveBody); code != 409 {
		t.Fatalf("stale revision = %d %s, want 409", code, raw)
	}

	// Deleting materialized "core" reverts cleanly back to the live synthesized legacy tier view.
	if code, raw := launcherCall(t, mux, "DELETE", "/api/v1/execution/pools/core?revision=1", ""); code != 200 {
		t.Fatalf("delete core = %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/core", "")
	if code != 200 {
		t.Fatalf("GET reverted core = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &coreView); err != nil {
		t.Fatal(err)
	}
	if coreView.Materialized || coreView.Source != proto.PoolSourceLegacyTier {
		t.Fatalf("expected live legacy fallback after delete, got %+v", coreView)
	}

	// Rollback restores the materialized "core" pool; a second rollback undoes the rollback.
	if code, raw := launcherCall(t, mux, "POST", "/api/v1/execution/pools/rollback", `{}`); code != 200 {
		t.Fatalf("rollback 1 = %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/core", "")
	if err := json.Unmarshal([]byte(body), &coreView); err != nil {
		t.Fatal(err)
	}
	if !coreView.Materialized || coreView.MaxConcurrentTasks != 4 {
		t.Fatalf("after rollback 1 = %+v", coreView)
	}
	if code, raw := launcherCall(t, mux, "POST", "/api/v1/execution/pools/rollback", `{}`); code != 200 {
		t.Fatalf("rollback undo = %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/core", "")
	if err := json.Unmarshal([]byte(body), &coreView); err != nil {
		t.Fatal(err)
	}
	if coreView.Materialized {
		t.Fatalf("after undo rollback = %+v", coreView)
	}
}

func TestExecutionPoolResolveStickyFailoverAndTaskPlanHook(t *testing.T) {
	s, f, _ := modelService(t)
	mux := http.Handler(s)
	ctx := context.Background()

	// Configure a fleet with two online machines (m1, m2) and one offline machine (m3).
	f.devices = []Device{
		{ID: "m1", Name: "box-1", Online: true, Home: "/home/u1"},
		{ID: "m2", Name: "box-2", Online: true, Home: "/home/u2"},
		{ID: "m3", Name: "box-3", Online: false, Home: "/home/u3"},
	}
	// Seed last-seen launchers on each machine so execDecl marks runtimes ready.
	if err := s.store().PutSetting(ctx, launchersZshrcKey, map[string][]proto.Launcher{
		"m1": {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
		"m2": {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
		"m3": {{Name: "claude", Agent: "claude"}},
	}); err != nil {
		t.Fatal(err)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}

	poolBody := `{
		"name":"Main Coding Pool",
		"kind":"node",
		"member_mode":"explicit",
		"machines":["m3","m1","m2"],
		"candidates":[
			{"spec":{"runtime":"codex","channel":"gw","model":"m1","effort":"high"},"speed":"fast"},
			{"spec":{"runtime":"claude","channel":"gw","model":"m1","effort":"high"}}
		],
		"max_concurrent_tasks":2
	}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/coding", poolBody); code != 200 {
		t.Fatalf("save coding pool: %d %s", code, raw)
	}

	// 1. Default resolve skips offline m3 and picks online m1 with candidate 0 (gw-codex).
	code, body := launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"coding"}`)
	if code != 200 {
		t.Fatalf("resolve default = %d %s", code, body)
	}
	var res proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Machine != "m1" || res.Launcher != "gw-codex" || res.Speed != "fast" || res.Verdict.Level != proto.CombinationAllowed || res.Reason != poolReasonFirst {
		t.Fatalf("default resolve = %+v", res)
	}

	// 2. Sticky affinity prefers online m2 when requested.
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"coding","sticky_machine":"m2"}`)
	if code != 200 {
		t.Fatalf("resolve sticky = %d %s", code, body)
	}
	res = proto.ExecutionPoolResolveResult{}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Machine != "m2" || !res.StickyHit || res.Reason != poolReasonSticky {
		t.Fatalf("sticky resolve = %+v", res)
	}

	// 3. Offline sticky machine fails over cleanly to online m1.
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"coding","sticky_machine":"m3"}`)
	if code != 200 {
		t.Fatalf("resolve failover = %d %s", code, body)
	}
	res = proto.ExecutionPoolResolveResult{}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Machine != "m1" || res.StickyHit || res.Reason != poolReasonFailover {
		t.Fatalf("failover resolve = %+v", res)
	}

	// 4. AllowedMachines narrows the eligible set to m2.
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"coding","allowed_machines":["m2"]}`)
	if code != 200 {
		t.Fatalf("resolve allowed = %d %s", code, body)
	}
	res = proto.ExecutionPoolResolveResult{}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Machine != "m2" {
		t.Fatalf("allowed_machines resolve = %+v", res)
	}

	// 5. Saturation accounting counts working sessions matching the pool.
	f.sessions = map[string][]proto.Session{
		"m1": {{SessionID: "s1", MachineID: "m1", Launcher: "gw-codex", Agent: "codex", State: proto.StateWorking}},
		"m2": {{SessionID: "s2", MachineID: "m2", Launcher: "gw-claude", Agent: "claude", State: proto.StateWorking}},
	}
	res, err := s.resolveExecutionPool(ctx, proto.ExecutionPoolResolveRequest{Pool: "coding"}, i18n.Lang("en"))
	if err != nil {
		t.Fatal(err)
	}
	if res.ActiveTasks != 2 || !res.Saturated {
		t.Fatalf("saturation = active %d saturated %v", res.ActiveTasks, res.Saturated)
	}

	// 6. applyTaskPool fills machine and defaults while preserving explicit overrides and readonly safety.
	task := PlanTask{Pool: "coding", Readonly: true}
	if err := s.applyTaskPool(ctx, &task); err != nil {
		t.Fatalf("applyTaskPool: %v", err)
	}
	if task.Machine != "m1" || task.Launcher != "gw-codex" || task.Model != "m1" || task.Effort != "high" || task.Speed != "fast" || task.Permission != "" {
		t.Fatalf("applied task = %+v", task)
	}

	// Explicit machine/effort override stays intact when pool resolves; unsupported model is rejected cleanly.
	taskOverride := PlanTask{Pool: "coding", Machine: "m2", Effort: "low"}
	if err := s.applyTaskPool(ctx, &taskOverride); err != nil {
		t.Fatalf("applyTaskPool override: %v", err)
	}
	if taskOverride.Machine != "m2" || taskOverride.Effort != "low" || taskOverride.Launcher != "gw-codex" {
		t.Fatalf("override task = %+v", taskOverride)
	}
	if err := s.applyTaskPool(ctx, &PlanTask{Pool: "coding", Machine: "m2", Model: "m-exp"}); err == nil {
		t.Fatal("unsupported model override should be rejected by combination check")
	}

	// Unknown pool fails cleanly; empty pool is a no-op.
	if err := s.applyTaskPool(ctx, &PlanTask{}); err != nil {
		t.Fatalf("empty pool should be no-op: %v", err)
	}
	if err := s.applyTaskPool(ctx, &PlanTask{Pool: "does-not-exist"}); err == nil {
		t.Fatal("unknown pool should fail")
	}

	// Read-only caller role cannot mutate pools (403 Forbidden).
	req := httptest.NewRequest("PUT", "/api/v1/execution/pools/other", strings.NewReader(poolBody))
	req.Header.Set("X-Persona-Role", "read")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("read role PUT = %d %s, want 403", w.Code, w.Body.String())
	}
}

func TestExecutionPoolDefaultSlotsStickyContinuesAndAdmissionCap(t *testing.T) {
	s, f, _ := modelService(t)
	mux := http.Handler(s)
	ctx := context.Background()

	f.devices = []Device{
		{ID: "m1", Name: "box-1", Online: true, Home: "/home/u1"},
		{ID: "m2", Name: "box-2", Online: true, Home: "/home/u2"},
	}
	if err := s.store().PutSetting(ctx, launchersZshrcKey, map[string][]proto.Launcher{
		"m1": {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
		"m2": {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
	}); err != nil {
		t.Fatal(err)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", testChannel); code != 200 {
		t.Fatalf("seed channel: %d %s", code, raw)
	}
	// Create one node pool (cap=1) and one API pool.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/coding", `{
		"name":"Coding Pool","kind":"node","member_mode":"explicit","machines":["m1","m2"],
		"spec":{"runtime":"codex","channel":"gw","model":"m1","effort":"high"},
		"max_concurrent_tasks":1
	}`); code != 200 {
		t.Fatalf("seed coding pool: %d %s", code, raw)
	}
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/bg-api", `{
		"name":"Background API","kind":"api",
		"spec":{"channel":"gw","model":"m1","effort":"low"}
	}`); code != 200 {
		t.Fatalf("seed bg-api pool: %d %s", code, raw)
	}

	// 1. Default slots infer sensible fallbacks before explicit save, and PUT /slots persists + dual-syncs legacy model_config.*.
	code, body := launcherCall(t, mux, "GET", "/api/v1/execution/pools", "")
	if code != 200 {
		t.Fatalf("GET pools = %d %s", code, body)
	}
	var catalog proto.ExecutionPoolCatalogView
	if err := json.Unmarshal([]byte(body), &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.DefaultSlots.Chat != "coding" || catalog.DefaultSlots.Agent != "coding" || catalog.DefaultSlots.Background != "bg-api" {
		t.Fatalf("inferred default_slots = %+v", catalog.DefaultSlots)
	}

	// Assigning an API pool to chat slot is rejected cleanly.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"chat":"bg-api"}`); code != 400 {
		t.Fatalf("api pool in chat slot = %d %s, want 400", code, raw)
	}

	// Saving the slots as they were inferred keeps them and writes no model_config.* record: a slot is written into
	// its purposes only when it changes (execution_pools_slots_test.go).
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/slots", `{"chat":"coding","background":"bg-api","agent":"coding"}`); code != 200 {
		t.Fatalf("PUT slots = %d %s", code, raw)
	}
	for _, id := range []string{"assistant", "agent.new", "kb"} {
		if rec, err := s.modelRecord(ctx, id); err != nil || rec.Binding != (ModelBinding{}) {
			t.Fatalf("model_config.%s after saving the inferred slots = %+v err=%v, want it untouched", id, rec, err)
		}
	}
	// The slots' pools are the only ones listed: no api-* pool beside bg-api.
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools", "")
	if code != 200 {
		t.Fatalf("GET pools after slot sync = %d %s", code, body)
	}
	catalog = proto.ExecutionPoolCatalogView{}
	if err := json.Unmarshal([]byte(body), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Pools) != 2 {
		t.Fatalf("expected 2 pools (coding + bg-api) without redundant api-* duplicates, got %d (%+v)", len(catalog.Pools), catalog.Pools)
	}

	// 2. Sticky continuation: applyTaskPool prefers the previous todo's linked agent machine (m2).
	s.todos.mu.Lock()
	if s.todos.todos == nil {
		s.todos.todos = map[string]*Todo{}
	}
	s.todos.todos["todo_prev"] = &Todo{
		ID:     "todo_prev",
		Agents: []TodoAgent{{MachineID: "m2", SessionID: "s_prev"}},
	}
	s.todos.mu.Unlock()
	contTask := PlanTask{Pool: "coding", Continues: "todo_prev"}
	if err := s.applyTaskPool(ctx, &contTask); err != nil {
		t.Fatalf("applyTaskPool continues: %v", err)
	}
	if contTask.Machine != "m2" {
		t.Fatalf("sticky continuation picked %q, want m2", contTask.Machine)
	}

	// 3. Pool concurrency cap integrates with admission limits + claimIfAllowed.
	lim := s.withPoolLimit(ctx, admissionLimits{directionCap: 8}, "coding", "gw-codex")
	if !lim.grouped || lim.group.Name != "pool:coding" || lim.group.Cap != 1 {
		t.Fatalf("withPoolLimit = %+v", lim)
	}
	release1, why1 := s.claimIfAllowed(ctx, "m1", "", lim)
	if why1 != nil {
		t.Fatalf("first pool claim refused: %v", why1)
	}
	defer release1()
	_, why2 := s.claimIfAllowed(ctx, "m2", "", lim)
	if why2 == nil || why2.Key != admissionGroupFullKey {
		t.Fatalf("second pool claim = %v, want %s", why2, admissionGroupFullKey)
	}
	release1()
	release3, why3 := s.claimIfAllowed(ctx, "m2", "", lim)
	if why3 != nil {
		t.Fatalf("post-release pool claim refused: %v", why3)
	}
	release3()

	// 4. Native local-login pool ("native:claude") saves cleanly even without a managed gateway channel
	// and resolves onto online machines carrying native claude login.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/claude-local", `{
		"name":"Claude Local Login",
		"kind":"node",
		"member_mode":"auto_matching",
		"spec":{"runtime":"claude","channel":"native:claude","model":"claude-sonnet-4-6","effort":"high"},
		"max_concurrent_tasks":3
	}`); code != 200 {
		t.Fatalf("save native local-login pool: %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"claude-local"}`)
	if code != 200 {
		t.Fatalf("resolve native local-login pool = %d %s", code, body)
	}
	var nativeRes proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &nativeRes); err != nil {
		t.Fatal(err)
	}
	if nativeRes.Machine != "m1" || nativeRes.Launcher != "claude" || nativeRes.Spec.Channel != "native:claude" || nativeRes.Verdict.Level != proto.CombinationAllowed {
		t.Fatalf("native local-login resolve = %+v", nativeRes)
	}

	// 5. Runtime-optional pool (runtime omitted) preserves empty runtime on save and dynamically picks
	// whichever runtime is ready on each target machine at resolve time.
	if err := s.store().PutSetting(ctx, launchersZshrcKey, map[string][]proto.Launcher{
		"m1": {{Name: "claude", Agent: "claude"}},
		"m2": {{Name: "codex", Agent: "codex"}},
	}); err != nil {
		t.Fatal(err)
	}
	s.models.zshrcMu.Lock()
	s.models.zshrc = nil
	s.models.zshrcMu.Unlock()
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/auto-rt", `{
		"name":"Auto Runtime Gateway",
		"kind":"node",
		"member_mode":"auto_matching",
		"spec":{"channel":"gw","model":"m1","effort":"medium"}
	}`); code != 200 {
		t.Fatalf("save runtime-optional pool: %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "GET", "/api/v1/execution/pools/auto-rt", "")
	if code != 200 {
		t.Fatalf("GET auto-rt = %d %s", code, body)
	}
	var autoView proto.ExecutionPoolView
	if err := json.Unmarshal([]byte(body), &autoView); err != nil {
		t.Fatal(err)
	}
	if autoView.Spec.Runtime != "" || autoView.Launcher != "" {
		t.Fatalf("runtime-optional pool should stay late-bound, got runtime=%q launcher=%q", autoView.Spec.Runtime, autoView.Launcher)
	}
	// Resolve constrained to m1 (claude only) picks gw-claude; constrained to m2 (codex only) picks gw-codex.
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"auto-rt","allowed_machines":["m1"]}`)
	var r1 proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &r1); err != nil || code != 200 || r1.Spec.Runtime != "claude" || r1.Launcher != "gw-claude" {
		t.Fatalf("auto-rt on m1 = %d %+v err=%v", code, r1, err)
	}
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"auto-rt","allowed_machines":["m2"]}`)
	var r2 proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &r2); err != nil || code != 200 || r2.Spec.Runtime != "codex" || r2.Launcher != "gw-codex" {
		t.Fatalf("auto-rt on m2 = %d %+v err=%v", code, r2, err)
	}

	// 6. Hybrid pool mixing local login (native:claude) + gateway fallback (runtime-optional gw).
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/hybrid-main", `{
		"name":"Hybrid Main Pool",
		"kind":"node",
		"member_mode":"auto_matching",
		"candidates":[
			{"spec":{"runtime":"claude","channel":"native:claude","model":"m1"}},
			{"spec":{"channel":"gw","model":"m1"}}
		]
	}`); code != 200 {
		t.Fatalf("save hybrid pool: %d %s", code, raw)
	}
	// On m1 (has native claude), candidate 0 wins; on m2 (codex only), candidate 1 falls back cleanly to gw-codex.
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"hybrid-main","allowed_machines":["m1"]}`)
	var h1 proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &h1); err != nil || code != 200 || h1.Candidate != 0 || h1.Spec.Channel != "native:claude" {
		t.Fatalf("hybrid on m1 = %d %+v err=%v", code, h1, err)
	}
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"hybrid-main","allowed_machines":["m2"]}`)
	var h2 proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &h2); err != nil || code != 200 || h2.Candidate != 1 || h2.Spec.Channel != "gw" || h2.Spec.Runtime != "codex" {
		t.Fatalf("hybrid on m2 = %d %+v err=%v", code, h2, err)
	}
}

func TestExecutionTopologyProjectPlacementAndModelRuntimeEdges(t *testing.T) {
	s, f, _ := modelService(t)
	mux := http.Handler(s)
	ctx := context.Background()

	f.devices = []Device{
		{ID: "devbox-1", Name: "DevBox 1", Online: true, Home: "/home/dev"},
		{ID: "devbox-2", Name: "DevBox 2", Online: true, Home: "/home/dev"},
		{ID: "mac-studio", Name: "Mac Studio", Online: true, Home: "/Users/dev"},
	}
	if err := s.store().PutSetting(ctx, launchersZshrcKey, map[string][]proto.Launcher{
		"devbox-1":   {{Name: "codex", Agent: "codex"}},
		"devbox-2":   {{Name: "claude", Agent: "claude"}, {Name: "codex", Agent: "codex"}},
		"mac-studio": {{Name: "claude", Agent: "claude"}, {Name: "agy", Agent: "agy"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Gateway with per-model runtime restriction via ChannelModel.edges:
	// claude-sonnet -> anthropic_messages only (Claude Code), gpt-5.4 -> openai_responses only (Codex).
	gwBody := `{
		"display_name": "Shared Gateway",
		"base_url": "https://gateway.example.com",
		"api_key": "demo-key",
		"endpoints": ["anthropic_messages", "openai_responses"],
		"models": [
			{"canonical": "claude-sonnet-4-6", "efforts": ["low","high"], "edges": [{"protocol": "anthropic_messages", "tier": "native"}]},
			{"canonical": "gpt-5.4", "efforts": ["low","high"], "edges": [{"protocol": "openai_responses", "tier": "native"}]}
		],
		"bindings": [
			{"runtime": "claude", "alias": "gw-claude", "model": "claude-sonnet-4-6"},
			{"runtime": "codex", "alias": "gw-codex", "model": "gpt-5.4"}
		]
	}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/channels/gw", gwBody); code != 200 {
		t.Fatalf("seed gateway: %d %s", code, raw)
	}

	// Save topology zones and project placement rules.
	topoBody := `{
		"revision": 0,
		"zones": [
			{"id": "corp-lan", "name": "Corp LAN", "machines": ["devbox-1", "devbox-2"]},
			{"id": "personal-mac", "name": "Personal Mac", "machines": ["mac-studio"]}
		],
		"project_routes": [
			{"id": "persona", "name": "Persona", "match": "/persona", "zone": "corp-lan", "default_pool": "main-hybrid"},
			{"id": "ios-app", "name": "iOS App", "match": "ios-app", "zone": "personal-mac"}
		]
	}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/topology", topoBody); code != 200 {
		t.Fatalf("PUT topology = %d %s", code, raw)
	}
	// Stale revision rejected with 409.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/topology", topoBody); code != 409 {
		t.Fatalf("stale topology PUT = %d %s, want 409", code, raw)
	}

	// Single global hybrid pool (no machine list!) serving all projects.
	poolBody := `{
		"name": "Main Hybrid",
		"kind": "node",
		"member_mode": "auto_matching",
		"candidates": [
			{"spec": {"runtime": "claude", "channel": "native:claude", "model": "claude-sonnet-4-6"}},
			{"spec": {"runtime": "codex", "channel": "native:codex", "model": "gpt-5.4"}},
			{"spec": {"channel": "gw", "model": "gpt-5.4"}}
		]
	}`
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/main-hybrid", poolBody); code != 200 {
		t.Fatalf("seed main-hybrid: %d %s", code, raw)
	}

	// 1. Same pool + project "ios-app" lands strictly on mac-studio (personal-mac zone) using native claude.
	code, body := launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"main-hybrid","project":"ios-app"}`)
	var res proto.ExecutionPoolResolveResult
	if err := json.Unmarshal([]byte(body), &res); err != nil || code != 200 {
		t.Fatalf("resolve ios-app = %d %s err=%v", code, body, err)
	}
	if res.MatchedProject != "ios-app" || res.Machine != "mac-studio" || res.Spec.Channel != "native:claude" {
		t.Fatalf("ios-app placement = %+v", res)
	}

	// 2. Same pool + cwd matching "/persona" lands strictly in corp-lan (devbox-1/2), never mac-studio.
	task := PlanTask{Pool: "main-hybrid", Cwd: "/data/work/persona"}
	if err := s.applyTaskPool(ctx, &task); err != nil {
		t.Fatalf("applyTaskPool persona: %v", err)
	}
	if task.Machine != "devbox-2" && task.Machine != "devbox-1" {
		t.Fatalf("persona landed on %q, want corp-lan machine", task.Machine)
	}

	// 3. Per-model runtime edge enforcement with runtime omitted:
	// gpt-5.4 only declares openai_responses edge -> NEVER runs on mac-studio (which lacks codex) and ONLY picks codex on devbox-2.
	if code, raw := launcherCall(t, mux, "PUT", "/api/v1/execution/pools/gpt-auto", `{
		"name": "GPT Auto",
		"kind": "node",
		"member_mode": "auto_matching",
		"spec": {"channel": "gw", "model": "gpt-5.4"}
	}`); code != 200 {
		t.Fatalf("seed gpt-auto: %d %s", code, raw)
	}
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"gpt-auto","allowed_machines":["devbox-2"]}`)
	res = proto.ExecutionPoolResolveResult{}
	if err := json.Unmarshal([]byte(body), &res); err != nil || code != 200 {
		t.Fatalf("resolve gpt-auto on devbox-2 = %d %s", code, body)
	}
	if res.Spec.Runtime != "codex" || res.Launcher != "gw-codex" {
		t.Fatalf("gpt-5.4 must restrict to codex via model edge, got %+v", res)
	}
	code, body = launcherCall(t, mux, "POST", "/api/v1/execution/pools/resolve", `{"pool":"gpt-auto","allowed_machines":["mac-studio"]}`)
	res = proto.ExecutionPoolResolveResult{}
	if err := json.Unmarshal([]byte(body), &res); err != nil || code != 200 {
		t.Fatalf("resolve gpt-auto on mac-studio = %d %s", code, body)
	}
	if res.Verdict.Level != proto.CombinationBlocked {
		t.Fatalf("gpt-5.4 on claude-only mac-studio must be blocked, got %+v", res)
	}
}
