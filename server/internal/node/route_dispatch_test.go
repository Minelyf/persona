package node

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestSessionRouteLeasesCapabilityAnnounced(t *testing.T) {
	n, _ := testNode(t)
	if !slices.Contains(n.capabilities(), nodeproto.SessionRouteLeases) {
		t.Fatalf("node capabilities %v missing %s", n.capabilities(), nodeproto.SessionRouteLeases)
	}
}

func TestRouteDispatchTwoAppServersSameHome(t *testing.T) {
	n := remoteTestNode(t)
	home := t.TempDir()
	f1, _ := connectRemoteFixture(t, n, home, "as-1", remoteRaw)
	f2, _ := connectRemoteFixture(t, n, home, "as-2", remoteRaw)
	id := n.registerCodex(home, remoteRaw, "")

	// Without a manager-chosen route (older manager), ambiguity stays refused and writes nothing.
	if _, err := n.handle(context.Background(), "session.send", json.RawMessage(`{"session_id":"`+id+`","text":"older manager"}`)); err == nil {
		t.Fatal("ambiguous multi-instance send without route unexpectedly succeeded")
	}
	if f1.count("turn/start")+f2.count("turn/start") != 0 {
		t.Fatalf("unexpected writes without route: f1=%d f2=%d", f1.count("turn/start"), f2.count("turn/start"))
	}

	// Listed row on the node keeps errCodexMultipleOwners read_only_reason (for older managers) while carrying
	// routes and loaded metadata so a session_route_leases_v1 manager can grant a lease and make it writable.
	row := listed(t, n)[id]
	if row.ReadOnlyReason != errCodexMultipleOwners.Error() || row.Capabilities.Send {
		t.Fatalf("node row should stay view-only for older managers: send=%v reason=%q", row.Capabilities.Send, row.ReadOnlyReason)
	}
	if len(row.Routes()) != 2 {
		t.Fatalf("node row Routes = %+v, want 2 app_server routes", row.Routes())
	}

	// session.attach with route joins exclusively the named instance.
	attachParams, _ := json.Marshal(map[string]any{
		"session_id": id,
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-1"},
	})
	if _, err := n.handle(context.Background(), "session.attach", attachParams); err != nil {
		t.Fatalf("routed session.attach to as-1 failed: %v", err)
	}
	if f1.count("thread/resume") != 1 || f2.count("thread/resume") != 0 {
		t.Fatalf("thread/resume counts after routed attach = (%d, %d), want (1, 0)", f1.count("thread/resume"), f2.count("thread/resume"))
	}

	// With route naming as-1, session.send delivers exclusively to as-1.
	params1, _ := json.Marshal(map[string]any{
		"session_id": id,
		"text":       "hello one",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-1"},
	})
	if _, err := n.handle(context.Background(), "session.send", params1); err != nil {
		t.Fatalf("routed send to as-1 failed: %v", err)
	}
	if f1.count("turn/start") != 1 || f2.count("turn/start") != 0 {
		t.Fatalf("turn/start counts after as-1 send = (%d, %d), want (1, 0)", f1.count("turn/start"), f2.count("turn/start"))
	}

	// With route naming as-2, session.send delivers exclusively to as-2.
	params2, _ := json.Marshal(map[string]any{
		"session_id": id,
		"text":       "hello two",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-2"},
	})
	if _, err := n.handle(context.Background(), "session.send", params2); err != nil {
		t.Fatalf("routed send to as-2 failed: %v", err)
	}
	if f1.count("turn/start") != 1 || f2.count("turn/start") != 1 {
		t.Fatalf("turn/start counts after as-2 send = (%d, %d), want (1, 1)", f1.count("turn/start"), f2.count("turn/start"))
	}

	// With route naming an unavailable instance, refuse without falling back to either live instance.
	paramsGone, _ := json.Marshal(map[string]any{
		"session_id": id,
		"text":       "must not fall back",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-gone"},
	})
	_, err := n.handle(context.Background(), "session.send", paramsGone)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != "route_unavailable" {
		t.Fatalf("unavailable route err = %v, want rpc.Error code route_unavailable", err)
	}
	if f1.count("turn/start") != 1 || f2.count("turn/start") != 1 {
		t.Fatalf("unavailable route wrote unexpectedly: (%d, %d)", f1.count("turn/start"), f2.count("turn/start"))
	}
}

func TestRouteDispatchRuntimeAndAppServerSwitch(t *testing.T) {
	const thread = "0e000000-0000-4000-8000-0000000000c1"
	n, _ := runtimeNode(t)
	home := codexRollouts(t, n, map[string]map[string]any{
		thread: {"source": "vscode", "session_id": thread},
	})
	f1, _ := connectRemoteFixture(t, n, home, "as-1", thread)

	var mu sync.Mutex
	var rtSends []json.RawMessage
	rt := dialRuntime(t, n, paseoHello())
	rt.peer.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		if method == "session.send" {
			mu.Lock()
			rtSends = append(rtSends, append(json.RawMessage(nil), params...))
			mu.Unlock()
			return map[string]any{"ok": true}, nil
		}
		return map[string]any{}, nil
	}
	_ = rt.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{
			"session_id": "paseo-c1", "agent": "codex", "title": "Shared thread",
			"cwd": "/w/app", "status": "idle", "codex_thread": thread,
		},
	}})
	waitFor(t, "runtime row with both routes", func() bool {
		row, ok := listed(t, n)["paseo-c1"]
		return ok && len(row.Routes()) == 2
	})

	// Route to the runtime: goes only to runtime, and strips "route" before forwarding.
	paramsRT, _ := json.Marshal(map[string]any{
		"session_id": "paseo-c1",
		"text":       "to runtime",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteRuntime, ID: "paseo/paseo-c1"},
	})
	if _, err := n.handle(context.Background(), "session.send", paramsRT); err != nil {
		t.Fatalf("routed send to runtime failed: %v", err)
	}
	mu.Lock()
	gotRTSends := len(rtSends)
	var forwarded map[string]json.RawMessage
	if gotRTSends == 1 {
		_ = json.Unmarshal(rtSends[0], &forwarded)
	}
	mu.Unlock()
	if gotRTSends != 1 || f1.count("turn/start") != 0 {
		t.Fatalf("after runtime-routed send: rt=%d as=%d, want (1, 0)", gotRTSends, f1.count("turn/start"))
	}
	if _, leaked := forwarded["route"]; leaked {
		t.Fatalf("route param leaked to external runtime: %s", forwarded["route"])
	}

	// Route the same runtime session ID to app_server:as-1: bypasses runtime and delivers to app-server.
	paramsAS, _ := json.Marshal(map[string]any{
		"session_id": "paseo-c1",
		"text":       "to app-server",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-1"},
	})
	if _, err := n.handle(context.Background(), "session.send", paramsAS); err != nil {
		t.Fatalf("routed send to app-server via runtime session id failed: %v", err)
	}
	mu.Lock()
	gotRTSends = len(rtSends)
	mu.Unlock()
	if gotRTSends != 1 || f1.count("turn/start") != 1 {
		t.Fatalf("after app-server-routed send: rt=%d as=%d, want (1, 1)", gotRTSends, f1.count("turn/start"))
	}
}

func TestSessionRouteFencingCapabilityAnnounced(t *testing.T) {
	n, _ := testNode(t)
	if !slices.Contains(n.capabilities(), nodeproto.SessionRouteFencing) {
		t.Fatalf("node capabilities %v missing %s", n.capabilities(), nodeproto.SessionRouteFencing)
	}
}

func assertStaleRouteNone(t *testing.T, err error) {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) {
		t.Fatalf("err = %v, want *rpc.Error code %s", err, proto.CodeStaleRoute)
	}
	if re.Code != proto.CodeStaleRoute {
		t.Fatalf("rpc error code = %q, want %q (err=%v)", re.Code, proto.CodeStaleRoute, err)
	}
	var data struct {
		Delivered string `json:"delivered"`
	}
	if err := json.Unmarshal(re.Data, &data); err != nil {
		t.Fatalf("stale_route data invalid json (%q): %v", string(re.Data), err)
	}
	if data.Delivered != "none" {
		t.Fatalf("stale_route delivered = %q, want \"none\" (data=%s)", data.Delivered, string(re.Data))
	}
}

func TestNodeRouteEpochFencing(t *testing.T) {
	n := remoteTestNode(t)
	home := t.TempDir()
	f1, _ := connectRemoteFixture(t, n, home, "as-1", remoteRaw)
	f2, _ := connectRemoteFixture(t, n, home, "as-2", remoteRaw)
	id := n.registerCodex(home, remoteRaw, "")

	// Manager handshake announces its process-scoped epoch prefix.
	infoParams, _ := json.Marshal(nodeproto.NodeInfoQuery{
		ManagerFeatures:  []string{nodeproto.SessionRouteLeases, nodeproto.SessionRouteFencing},
		RouteEpochPrefix: "mgrA",
	})
	if _, err := n.handle(context.Background(), "node.info", infoParams); err != nil {
		t.Fatalf("node.info failed: %v", err)
	}

	sendFenced := func(route proto.SessionRouteRef, epoch proto.SessionRouteEpoch, text string) error {
		raw, _ := json.Marshal(map[string]any{
			"session_id":  id,
			"text":        text,
			"route":       route,
			"route_epoch": epoch,
		})
		_, err := n.handle(context.Background(), "session.send", raw)
		return err
	}
	r1 := proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-1"}
	r2 := proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "as-2"}

	// Epoch mgrA:1 on as-1 succeeds.
	writes := func(f interface{ count(string) int }) int { return f.count("turn/start") + f.count("turn/steer") }
	if err := sendFenced(r1, "mgrA:1", "m1"); err != nil {
		t.Fatalf("mgrA:1 failed: %v", err)
	}
	// Advancing to mgrA:2 on as-2 succeeds.
	if err := sendFenced(r2, "mgrA:2", "m2"); err != nil {
		t.Fatalf("mgrA:2 failed: %v", err)
	}
	if writes(f1) != 1 || writes(f2) != 1 {
		t.Fatalf("counts = (%d, %d), want (1, 1)", writes(f1), writes(f2))
	}

	// Delayed write carrying stale epoch mgrA:1 is refused with stale_route + delivered:"none", zero delivery.
	assertStaleRouteNone(t, sendFenced(r1, "mgrA:1", "stale-1"))
	if writes(f1) != 1 || writes(f2) != 1 {
		t.Fatalf("stale write delivered! counts = (%d, %d)", writes(f1), writes(f2))
	}

	// Same epoch mgrA:2 with mismatched route r1 is refused with stale_route + delivered:"none".
	assertStaleRouteNone(t, sendFenced(r1, "mgrA:2", "wrong-route"))
	if writes(f1) != 1 || writes(f2) != 1 {
		t.Fatalf("mismatched-route write delivered! counts = (%d, %d)", writes(f1), writes(f2))
	}

	// Malformed route_epoch is refused with stale_route + delivered:"none".
	assertStaleRouteNone(t, sendFenced(r2, "not-an-epoch", "bad"))
	assertStaleRouteNone(t, sendFenced(r2, "mgrA:0", "zero"))

	// Proactive session.route_fence event advances fence to mgrA:3 on as-1; older mgrA:2 is now refused.
	fenceRaw, _ := json.Marshal(map[string]any{
		"session_id":  id,
		"route":       r1,
		"route_epoch": "mgrA:3",
	})
	if !n.onRouteFenceEvent(nodeproto.EventRouteFence, fenceRaw) {
		t.Fatal("onRouteFenceEvent returned false for session.route_fence")
	}
	assertStaleRouteNone(t, sendFenced(r2, "mgrA:2", "stale-after-fence"))
	if err := sendFenced(r1, "mgrA:3", "m3"); err != nil {
		t.Fatalf("mgrA:3 after fence failed: %v", err)
	}
	if writes(f1) != 2 || writes(f2) != 1 {
		t.Fatalf("after mgrA:3: counts = (%d, %d), want (2, 1)", writes(f1), writes(f2))
	}

	// Closing fence (lease dropped to single-route) refuses stale mgrA:3.
	closeRaw, _ := json.Marshal(map[string]any{
		"session_id":  id,
		"route_epoch": "mgrA:4",
	})
	n.onRouteFenceEvent(nodeproto.EventRouteFence, closeRaw)
	assertStaleRouteNone(t, sendFenced(r1, "mgrA:3", "stale-after-close"))
	assertStaleRouteNone(t, sendFenced(r1, "mgrA:4", "closed-epoch"))

	// Manager restart announces a new RouteEpochPrefix (mgrB): old mgrA writes are refused even with high seq,
	// while new mgrB:1 succeeds.
	infoB, _ := json.Marshal(nodeproto.NodeInfoQuery{
		ManagerFeatures:  []string{nodeproto.SessionRouteLeases, nodeproto.SessionRouteFencing},
		RouteEpochPrefix: "mgrB",
	})
	if _, err := n.handle(context.Background(), "node.info", infoB); err != nil {
		t.Fatalf("second node.info failed: %v", err)
	}
	assertStaleRouteNone(t, sendFenced(r1, "mgrA:99", "old-manager"))
	if err := sendFenced(r2, "mgrB:1", "new-manager"); err != nil {
		t.Fatalf("mgrB:1 after manager restart failed: %v", err)
	}
	if writes(f1) != 2 || writes(f2) != 2 {
		t.Fatalf("after manager restart: counts = (%d, %d), want (2, 2)", writes(f1), writes(f2))
	}
}

func TestCleanRuntimeRouteParamsStripsEpoch(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"session_id":  "old-id",
		"text":        "hi",
		"route":       proto.SessionRouteRef{Kind: proto.SessionRouteRuntime, ID: "paseo/s1"},
		"route_epoch": "mgrA:5",
	})
	cleaned := cleanRuntimeRouteParams(raw, "s1")
	var m map[string]any
	if err := json.Unmarshal(cleaned, &m); err != nil {
		t.Fatal(err)
	}
	if _, has := m["route"]; has {
		t.Fatalf("route leaked: %+v", m)
	}
	if _, has := m["route_epoch"]; has {
		t.Fatalf("route_epoch leaked: %+v", m)
	}
	if m["session_id"] != "s1" || m["text"] != "hi" {
		t.Fatalf("unexpected cleaned params: %+v", m)
	}
}

func TestNodeReportsExternalTurnOnCodexAppServer(t *testing.T) {
	n := remoteTestNode(t)
	home := t.TempDir()
	f, _ := connectRemoteFixture(t, n, home, "as-1", remoteRaw)
	id := n.registerCodex(home, remoteRaw, "")

	// A turn started by Persona via session.send is NOT external.
	sendParams, _ := json.Marshal(map[string]any{"session_id": id, "text": "from persona"})
	if _, err := n.handle(context.Background(), "session.send", sendParams); err != nil {
		t.Fatalf("persona send failed: %v", err)
	}
	if row := listed(t, n)[id]; row.ExternalTurn() {
		t.Fatalf("persona-started turn reported ExternalTurn=true: %+v", row)
	}

	// Complete the persona-started turn.
	f.push(map[string]any{
		"method": "turn/completed",
		"params": map[string]any{
			"threadId": remoteRaw,
			"turn":     map[string]any{"id": "turn-1", "status": "completed"},
		},
	})
	waitFor(t, "persona turn completed", func() bool {
		row := listed(t, n)[id]
		return row.Status == proto.StatusDone && !row.ExternalTurn()
	})

	// Now an external client starts a turn directly on the app-server (no Persona turn/start).
	f.push(map[string]any{
		"method": "turn/started",
		"params": map[string]any{
			"threadId": remoteRaw,
			"turn":     map[string]any{"id": "ext-turn-99"},
		},
	})
	waitFor(t, "external turn reported on listed row", func() bool {
		row := listed(t, n)[id]
		return row.Status == proto.StatusWorking && row.ExternalTurn()
	})

	// External turn enters StatusBlocked (e.g. waitingOnApproval): ExternalTurn remains true.
	f.push(map[string]any{
		"method": "thread/status/changed",
		"params": map[string]any{
			"threadId": remoteRaw,
			"status":   map[string]any{"type": "active", "activeFlags": []string{"waitingOnApproval"}},
		},
	})
	waitFor(t, "blocked external turn still reports external_turn", func() bool {
		row := listed(t, n)[id]
		return row.Status == proto.StatusBlocked && row.ExternalTurn()
	})

	// When the external turn finishes, ExternalTurn clears.
	f.push(map[string]any{
		"method": "turn/completed",
		"params": map[string]any{
			"threadId": remoteRaw,
			"turn":     map[string]any{"id": "ext-turn-99", "status": "completed"},
		},
	})
	waitFor(t, "external turn cleared on completion", func() bool {
		row := listed(t, n)[id]
		return row.Status == proto.StatusDone && !row.ExternalTurn()
	})
}

func TestNodeRouteEpochFencingOnResumeWakeAndAlias(t *testing.T) {
	n, _, _, _ := setNode(t)
	n.noteRouteEpochPrefix("mgrA")

	canonical := "canon-fence-1"
	alias := "alias-fence-1"
	n.mu.Lock()
	if n.idAlias == nil {
		n.idAlias = map[string]paneAlias{}
	}
	n.idAlias[alias] = paneAlias{id: canonical}
	n.mu.Unlock()

	routeA := proto.SessionRouteRef{Kind: proto.SessionRouteAppServer, ID: "inst-a"}
	n.advanceRouteFence(canonical, routeA, "mgrA:5")

	for _, tc := range []struct {
		name   string
		method string
		params map[string]any
	}{
		{
			name:   "stale resumed session.start",
			method: "session.start",
			params: map[string]any{"resume_session_id": canonical, "route": routeA, "route_epoch": "mgrA:4"},
		},
		{
			name:   "stale session.a2a.wake",
			method: "session.a2a.wake",
			params: map[string]any{"session_id": canonical, "text": "hi", "route": routeA, "route_epoch": "mgrA:4"},
		},
		{
			name:   "stale aliased session.send",
			method: "session.send",
			params: map[string]any{"session_id": alias, "text": "hi", "route": routeA, "route_epoch": "mgrA:4"},
		},
		{
			name:   "stale aliased resumed session.start",
			method: "session.start",
			params: map[string]any{"resume_session_id": alias, "route": routeA, "route_epoch": "mgrA:4"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.params)
			_, err := n.handle(context.Background(), tc.method, raw)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != proto.CodeStaleRoute {
				t.Fatalf("err = %v, want rpc.Error %s", err, proto.CodeStaleRoute)
			}
			var data struct {
				Delivered string `json:"delivered"`
			}
			if json.Unmarshal(re.Data, &data) != nil || data.Delivered != "none" {
				t.Fatalf("data = %s, want delivered:none", string(re.Data))
			}
		})
	}
}

func TestRouteDispatchContestedTerminalHosts(t *testing.T) {
	n, h1, h2, _ := setNode(t)
	if err := n.refreshHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Route explicitly to orcaPane even though herdrPane owns sidShared locally.
	paramsOrca, _ := json.Marshal(map[string]any{
		"session_id": sidShared,
		"text":       "hello orca",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteTerminal, ID: proto.SessionRouteID(orcaPane)},
	})
	if _, err := n.handle(context.Background(), "session.keys", paramsOrca); err != nil {
		t.Fatalf("routed session.keys to orcaPane failed: %v", err)
	}
	if len(h1.sentText()) != 0 || len(h2.sentText()) != 1 {
		t.Fatalf("text sent to (herdr, orca) = (%d, %d), want (0, 1)", len(h1.sentText()), len(h2.sentText()))
	}

	// Unavailable terminal route fails closed with route_unavailable and sends no text.
	paramsGone, _ := json.Marshal(map[string]any{
		"session_id": sidShared,
		"text":       "must not send",
		"route":      proto.SessionRouteRef{Kind: proto.SessionRouteTerminal, ID: "orca:missing"},
	})
	_, err := n.handle(context.Background(), "session.keys", paramsGone)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != "route_unavailable" {
		t.Fatalf("unavailable terminal route err = %v, want rpc.Error code route_unavailable", err)
	}
	if len(h1.sentText()) != 0 || len(h2.sentText()) != 1 {
		t.Fatalf("unavailable terminal route sent text: (%d, %d)", len(h1.sentText()), len(h2.sentText()))
	}
}
