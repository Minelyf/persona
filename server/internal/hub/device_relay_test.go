package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/rpc"
	"pgregory.net/rapid"
)

type deviceRelayCallFrame = extwire.DeviceRelayCallFrame
type deviceRelayCancelFrame = extwire.DeviceRelayCancelFrame

const (
	deviceRelayFrameCall            = extwire.DeviceRelayFrameCall
	deviceRelayFrameCancel          = extwire.DeviceRelayFrameCancel
	deviceRelayMaxMetaBytes         = 16 << 10
	deviceRelayMaxChannelsPerClient = 16
	deviceRelayMaxPayloadBytes      = 512 << 10
	deviceRelayMaxResultBytes       = 4 << 20
	deviceRelayMaxErrorMessageBytes = 4 << 10
	deviceRelayMaxInFlightPerDevice = 8
)

func relayAppParams(extension string, request json.RawMessage) json.RawMessage {
	raw, _ := json.Marshal(struct {
		Extension string          `json:"extension"`
		Request   json.RawMessage `json:"request"`
	}{Extension: extension, Request: request})
	return raw
}

func callRelayApp[T any](ctx context.Context, h *Hub, from, extension, method string, request json.RawMessage) (T, error) {
	var zero T
	raw, handled, err := h.extAppCall(ctx, from, assistantwire.AppCall{AppID: extwire.AppHub, Method: method, Params: relayAppParams(extension, request)})
	if !handled {
		return zero, fmt.Errorf("relay method %s was not handled", method)
	}
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, err
	}
	return out, nil
}

func (h *Hub) hubDeviceRelayCall(ctx context.Context, from, owner string, raw json.RawMessage) (wire.DeviceRelayCallResult, error) {
	return callRelayApp[wire.DeviceRelayCallResult](ctx, h, from, owner, extwire.HubDeviceRelayCall, raw)
}
func (h *Hub) hubDeviceRelayCallOrigin(ctx context.Context, from, owner string, raw json.RawMessage, origin *wire.DeviceRelayOriginBinding) (wire.DeviceRelayCallResult, error) {
	return h.deviceRelay.Call(ctx, from, owner, raw, origin, h.phoneKnownForRelay)
}
func (h *Hub) hubDeviceRelayCancel(from, owner string, raw json.RawMessage) (wire.DeviceRelayCancelResult, error) {
	return callRelayApp[wire.DeviceRelayCancelResult](context.Background(), h, from, owner, extwire.HubDeviceRelayCancel, raw)
}
func (h *Hub) hubDeviceRelayDevices(raw json.RawMessage) (wire.DeviceRelayDevicesResult, error) {
	return callRelayApp[wire.DeviceRelayDevicesResult](context.Background(), h, "mgr-1", "ext-a", extwire.HubDeviceRelayDevices, raw)
}

type relayTestReply struct {
	result wire.DeviceRelayCallResult
	err    error
}

type relayTestFataler interface{ Fatalf(string, ...any) }

func startTestRelayCall(ctx context.Context, h *Hub, manager, owner, request string) <-chan relayTestReply {
	reply := make(chan relayTestReply, 1)
	go func() {
		result, err := h.hubDeviceRelayCall(ctx, manager, owner, json.RawMessage(request))
		reply <- relayTestReply{result, err}
	}()
	return reply
}

func receiveTestRelay[T any](t relayTestFataler, ch <-chan T) T {
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for relay %T", ch)
		var zero T
		return zero
	}
}

func readTestRelayFrame[T any](t relayTestFataler, c *client) T {
	var frame T
	if err := json.Unmarshal(receiveTestRelay(t, c.out), &frame); err != nil {
		t.Fatalf("decode relay frame: %v", err)
	}
	return frame
}

func testRelaySuccess(frame deviceRelayCallFrame, result string) []byte {
	return fmt.Appendf(nil, `{"type":"device_relay_result","channel":%q,"call_id":%q,"ok":true,"result":%s}`, frame.Channel, frame.CallID, result)
}

func requireRelayCode(t testing.TB, err error, code string) {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func assertNoRelayFrame(t testing.TB, c *client) {
	t.Helper()
	select {
	case stray := <-c.out:
		t.Fatalf("unexpected relay frame: %s", stray)
	default:
	}
}

func waitTestRelayGroup(t testing.TB, wg *sync.WaitGroup) {
	t.Helper()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	receiveTestRelay(t, done)
}

func addTestRelayClient(t *testing.T, h *Hub, deviceID, role string, sim bool, since time.Time) (*client, chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	c := &client{hub: h, out: make(chan []byte, 64), done: done, device: deviceID, role: role, sim: sim, since: since, activeAt: since}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.attachDeviceRelay(c, "")
	h.mu.Unlock()
	t.Cleanup(func() { h.dropClient(c) })
	return c, done
}

func relayRegisterFrame(channel, deviceID, name, platform, appVersion string, meta any) []byte {
	m := map[string]any{"type": "device_relay_register", "channel": channel, "protocol_version": 1, "device_id": deviceID, "device_name": name}
	if platform != "" {
		m["platform"] = platform
	}
	if appVersion != "" {
		m["app_version"] = appVersion
	}
	if meta != nil {
		m["meta"] = meta
	}
	b, _ := json.Marshal(m)
	return b
}

func regRelay(h *Hub, c *client, channel, deviceID string) {
	h.onClientMessage(context.Background(), c, relayRegisterFrame(channel, deviceID, deviceID, "android", "1.0", nil))
}

func TestDeviceRelayRegistrationIsolationLimitsAndDiscovery(t *testing.T) {
	h, now := newTestHub(t), time.Now().UTC()
	for _, denied := range []struct{ id, role string }{{"dev_watch", roleAnswer}, {"dev_scoped", roleScoped}, {"dev_readonly", roleReadOnly}, {"pair_transient", roleFull}} {
		c, _ := addTestRelayClient(t, h, denied.id, denied.role, false, now)
		h.onClientMessage(t.Context(), c, relayRegisterFrame("alpha", denied.id, denied.id, "web", "1.0", map[string]any{"k": 1}))
	}
	droppedClient, droppedDone := addTestRelayClient(t, h, "dev_dropped_reg", roleFull, false, now)
	close(droppedDone)
	h.dropClient(droppedClient)
	regRelay(h, droppedClient, "alpha", "dev_dropped_reg")

	simClient, _ := addTestRelayClient(t, h, "dev_sim", roleFull, true, now.Add(4*time.Second))
	secondReal, _ := addTestRelayClient(t, h, "dev_second", roleFull, false, now.Add(2*time.Second))
	secondReal.mu.Lock()
	secondReal.meta.Platform, secondReal.meta.Version = "ios", "2.1.0"
	secondReal.mu.Unlock()
	oldPrimary, _ := addTestRelayClient(t, h, "dev_primary", roleFull, false, now.Add(1*time.Second))
	newPrimary, _ := addTestRelayClient(t, h, "dev_primary", roleFull, false, now.Add(3*time.Second))
	h.mu.Lock()
	h.primaryPhone = phonePrimary{CredentialID: "dev_primary", Name: "Primary"}
	h.mu.Unlock()

	h.onClientMessage(t.Context(), simClient, relayRegisterFrame("alpha", "dev_sim", "Simulator", "android", "1.0", map[string]any{"sim": true}))
	h.onClientMessage(t.Context(), secondReal, relayRegisterFrame("alpha", "dev_second", "Second", "", "", map[string]any{"tier": "b"}))
	h.onClientMessage(t.Context(), secondReal, relayRegisterFrame("beta", "dev_second", "Second", "ios", "2.1.0", map[string]any{"secret": "beta_only"}))
	h.onClientMessage(t.Context(), oldPrimary, relayRegisterFrame("alpha", "dev_spoofed", "Old Conn", "android", "1.0", map[string]any{"rev": 1}))
	h.onClientMessage(t.Context(), newPrimary, relayRegisterFrame("alpha", "dev_spoofed", "Primary New", "android", "1.4", map[string]any{"rev": 2}))
	h.onClientMessage(t.Context(), secondReal, relayRegisterFrame("gamma", "dev_second", "Second", "ios", "2.1.0", []int{1, 2, 3}))
	h.onClientMessage(t.Context(), secondReal, relayRegisterFrame("gamma", "dev_second", "Second", "ios", "2.1.0", map[string]any{"blob": strings.Repeat("x", deviceRelayMaxMetaBytes)}))
	h.onClientMessage(t.Context(), secondReal, relayRegisterFrame("BadUpper", "dev_second", "Second", "ios", "2.1.0", map[string]any{}))

	capClient, _ := addTestRelayClient(t, h, "dev_cap", roleFull, false, now.Add(5*time.Second))
	for i := range deviceRelayMaxChannelsPerClient {
		h.onClientMessage(t.Context(), capClient, relayRegisterFrame(fmt.Sprintf("ch_%02d", i), "dev_cap", "Cap", "linux", "1.0", map[string]any{"i": i}))
	}
	h.onClientMessage(t.Context(), capClient, relayRegisterFrame("ch_overflow", "dev_cap", "Cap", "linux", "1.0", map[string]any{"i": 99}))
	h.onClientMessage(t.Context(), capClient, relayRegisterFrame("ch_00", "dev_cap", "Cap Updated", "linux", "1.1", map[string]any{"updated": true}))
	capView, capErr := h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"ch_00"}`))
	if capErr != nil || len(capView.Devices) != 1 || capView.Devices[0].Name != "Cap Updated" {
		t.Fatalf("updated channel was not retained: %+v %v", capView, capErr)
	}
	overflowView, overflowErr := h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"ch_overflow"}`))
	if overflowErr != nil || len(overflowView.Devices) != 0 {
		t.Fatalf("overflow channel was registered: %+v %v", overflowView, overflowErr)
	}
	phoneTools := len(h.phoneTools)
	h.mu.Lock()
	phoneTools = len(h.phoneTools)
	h.mu.Unlock()
	if view := h.phonePrimaryView([]db.DeviceToken{{ID: "dev_primary"}}); len(h.phoneToolList()) != 0 || phoneTools != 0 || len(view.Candidates) != 0 {
		t.Fatalf("device relay polluted phone tools: tools=%d view=%+v", phoneTools, view.Candidates)
	}

	raw, handled, err := h.extAppCall(t.Context(), "mgr-1", assistantwire.AppCall{AppID: extwire.AppHub, Method: extwire.HubDeviceRelayDevices, Params: json.RawMessage(`{"extension":"ext-a","request":{"channel":"alpha"}}`)})
	var res wire.DeviceRelayDevicesResult
	if !handled || err != nil || json.Unmarshal(raw, &res) != nil || len(res.Devices) != 3 || res.Devices[0].DeviceID != "dev_primary" || res.Devices[0].Name != "Primary New" || !res.Devices[0].Primary || string(res.Devices[0].Meta) != `{"rev":2}` ||
		res.Devices[1].DeviceID != "dev_second" || res.Devices[1].Platform != "ios" || res.Devices[1].AppVersion != "2.1.0" || res.Devices[2].DeviceID != "dev_sim" {
		t.Fatalf("devices(alpha): handled=%v err=%v res=%+v", handled, err, res)
	}
	betaRes, betaErr := h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"beta"}`))
	gammaRes, gammaErr := h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"gamma"}`))
	if betaErr != nil || len(betaRes.Devices) != 1 || betaRes.Devices[0].DeviceID != "dev_second" || string(betaRes.Devices[0].Meta) != `{"secret":"beta_only"}` || gammaErr != nil || len(gammaRes.Devices) != 0 {
		t.Fatalf("devices beta=%+v err=%v gamma=%+v err=%v", betaRes, betaErr, gammaRes, gammaErr)
	}
}

func TestDeviceRelayTargetedRoutingSpoofAndPayloadLimits(t *testing.T) {
	h, now := newTestHub(t), time.Now().UTC()
	devA, _ := addTestRelayClient(t, h, "dev_a", roleFull, false, now)
	devB, _ := addTestRelayClient(t, h, "dev_b", roleFull, false, now.Add(time.Second))
	addTestRelayClient(t, h, "dev_nochan", roleFull, false, now.Add(2*time.Second))
	h.mu.Lock()
	h.primaryPhone = phonePrimary{CredentialID: "dev_a", Name: "Dev A"}
	h.mu.Unlock()
	regRelay(h, devA, "alpha", "dev_a")
	regRelay(h, devB, "alpha", "dev_b")

	_, err := h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_missing","channel":"alpha"}`))
	requireRelayCode(t, err, "device_not_found")
	_, err = h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_nochan","channel":"alpha"}`))
	requireRelayCode(t, err, "channel_unavailable")
	for _, bad := range []string{
		`{}`, `{"device_id":"dev_b","channel":"Bad"}`, `{"device_id":"dev_b","channel":"alpha","extra":true}`, `{"device_id":"dev_b","channel":"alpha","payload":[1,2,3]}`,
		`{"device_id":"","channel":"alpha"}`, `{"device_id":"dev_b","channel":"alpha","timeout_ms":999}`, `{"device_id":"dev_b","channel":"alpha","timeout_ms":60001}`, `{"device_id":"dev_b","channel":"alpha","timeout_ms":-1}`,
		`{"device_id":"dev_b","channel":"alpha","call_id":"` + strings.Repeat("c", 129) + `"}`,
		fmt.Sprintf(`{"device_id":"dev_b","channel":"alpha","payload":{"blob":"%s"}}`, strings.Repeat("a", deviceRelayMaxPayloadBytes)),
	} {
		_, err = h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(bad))
		requireRelayCode(t, err, "invalid_params")
	}

	reply := startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_b","channel":"alpha","call_id":"dr_b1","timeout_ms":10000,"payload":{"step":1,"url":"persona://settings/connectors/phone"}}`)
	dispatched := readTestRelayFrame[deviceRelayCallFrame](t, devB)
	assertNoRelayFrame(t, devA)
	if dispatched.Type != deviceRelayFrameCall || dispatched.Channel != "alpha" || dispatched.CallID == "" || dispatched.CallID == "dr_b1" || dispatched.DeadlineMs != 8000 || string(dispatched.Payload) != `{"step":1,"url":"persona://settings/connectors/phone"}` {
		t.Fatalf("unexpected dispatched frame: %+v", dispatched)
	}
	_, err = h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_b","channel":"alpha","call_id":"dr_b1"}`))
	requireRelayCode(t, err, "invalid_params")
	h.onClientMessage(t.Context(), devA, testRelaySuccess(dispatched, `{"spoof":1}`))
	h.onClientMessage(t.Context(), devB, testRelaySuccess(deviceRelayCallFrame{Channel: "beta", CallID: dispatched.CallID}, `{"spoof":2}`))
	h.onClientMessage(t.Context(), devB, testRelaySuccess(dispatched, `{"value":42}`))
	got := receiveTestRelay(t, reply)
	if res := got.result; got.err != nil || !res.Ok || res.CallID != "dr_b1" || res.DeviceID != "dev_b" || res.Channel != "alpha" || string(res.Result) != `{"value":42}` {
		t.Fatalf("unexpected result: %+v, err=%v", res, got.err)
	}

	reply = startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_b","channel":"alpha","call_id":"dr_err","timeout_ms":5000}`)
	failedCall := readTestRelayFrame[deviceRelayCallFrame](t, devB)
	h.onClientMessage(t.Context(), devB, fmt.Appendf(nil, `{"type":"device_relay_result","channel":"alpha","call_id":%q,"ok":false,"error":{"code":"permission_needed","message":%q}}`, failedCall.CallID, strings.Repeat("m", deviceRelayMaxErrorMessageBytes+256)))
	got = receiveTestRelay(t, reply)
	if res := got.result; got.err != nil || res.Ok || res.Error == nil || res.Error.Code != "permission_needed" || len(res.Error.Message) > deviceRelayMaxErrorMessageBytes {
		t.Fatalf("unexpected device error result: %+v, err=%v", res, got.err)
	}

	reply = startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_b","channel":"alpha","call_id":"dr_big","timeout_ms":5000}`)
	bigCall := readTestRelayFrame[deviceRelayCallFrame](t, devB)
	h.onClientMessage(t.Context(), devB, testRelaySuccess(bigCall, fmt.Sprintf(`{"data":%q}`, strings.Repeat("z", deviceRelayMaxResultBytes))))
	requireRelayCode(t, receiveTestRelay(t, reply).err, "response_too_large")

	devFull, _ := addTestRelayClient(t, h, "dev_full", roleFull, false, now.Add(3*time.Second))
	devFull.out = make(chan []byte, 1)
	devFull.out <- []byte(`{"type":"occupy"}`)
	regRelay(h, devFull, "alpha", "dev_full")
	_, err = h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_full","channel":"alpha","call_id":"dr_qfull","timeout_ms":10000}`))
	requireRelayCode(t, err, "device_disconnected")
}

func TestDeviceRelayFastFailDisconnectAndUnregister(t *testing.T) {
	h, now := newTestHub(t), time.Now().UTC()
	devDrop, doneDrop := addTestRelayClient(t, h, "dev_drop", roleFull, false, now)
	regRelay(h, devDrop, "alpha", "dev_drop")
	reply := startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_drop","channel":"alpha","call_id":"dr_drop","timeout_ms":20000}`)
	receiveTestRelay(t, devDrop.out)
	start := time.Now()
	close(doneDrop)
	h.dropClient(devDrop)
	requireRelayCode(t, receiveTestRelay(t, reply).err, "device_disconnected")
	if time.Since(start) > 2*time.Second {
		t.Fatalf("disconnect took too long: %v", time.Since(start))
	}
	assertNoRelayFrame(t, devDrop)
	h.dropClient(devDrop)
	assertNoRelayFrame(t, devDrop)
	_, err := h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_drop","channel":"alpha"}`))
	requireRelayCode(t, err, "device_offline")

	devMulti, _ := addTestRelayClient(t, h, "dev_multi", roleFull, false, now.Add(time.Second))
	regRelay(h, devMulti, "alpha", "dev_multi")
	regRelay(h, devMulti, "beta", "dev_multi")
	alpha := startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_multi","channel":"alpha","call_id":"dr_m_alpha","timeout_ms":15000}`)
	beta := startTestRelayCall(t.Context(), h, "mgr", "ext-b", `{"device_id":"dev_multi","channel":"beta","call_id":"dr_m_beta","timeout_ms":15000}`)
	var betaFrame deviceRelayCallFrame
	for range 2 {
		if frame := readTestRelayFrame[deviceRelayCallFrame](t, devMulti); frame.Channel == "beta" {
			betaFrame = frame
		}
	}
	h.onClientMessage(t.Context(), devMulti, []byte(`{"type":"device_relay_unregister","channel":"alpha"}`))
	requireRelayCode(t, receiveTestRelay(t, alpha).err, "channel_unavailable")
	assertNoRelayFrame(t, devMulti)
	h.onClientMessage(t.Context(), devMulti, []byte(`{"type":"device_relay_unregister","channel":"alpha"}`))
	assertNoRelayFrame(t, devMulti)
	h.onClientMessage(t.Context(), devMulti, testRelaySuccess(betaFrame, `{"beta":true}`))
	if got := receiveTestRelay(t, beta); got.err != nil || !got.result.Ok || got.result.Channel != "beta" || got.result.CallID != "dr_m_beta" {
		t.Fatalf("unexpected beta reply: %+v", got)
	}
}

func TestDeviceRelayCancelAndReusePublicID(t *testing.T) {
	h := newTestHub(t)
	device, _ := addTestRelayClient(t, h, "dev_cancel", roleFull, false, time.Now())
	h.onClientMessage(t.Context(), device, relayRegisterFrame("alpha", "dev_cancel", "Cancel", "android", "1.0", nil))
	const publicID = "dr_owned"
	const request = `{"device_id":"dev_cancel","channel":"alpha","call_id":"` + publicID + `"`
	cancelRequest := json.RawMessage(request + `,"reason":"user_stop"}`)
	seen := make(map[wire.DeviceRelayCallID]bool)
	startCall := func(ctx context.Context, owner, params string) (<-chan relayTestReply, deviceRelayCallFrame) {
		t.Helper()
		reply := startTestRelayCall(ctx, h, "mgr-1", owner, request+params+`}`)
		frame := readTestRelayFrame[deviceRelayCallFrame](t, device)
		if frame.Type != deviceRelayFrameCall ||
			frame.Channel != "alpha" || frame.CallID == "" || frame.CallID == publicID || seen[frame.CallID] {
			t.Fatalf("expected a fresh wire ID for %s, got %+v", owner, frame)
		}
		seen[frame.CallID] = true
		return reply, frame
	}
	checkCancel := func(reply <-chan relayTestReply, call deviceRelayCallFrame, reason, code string) {
		t.Helper()
		requireRelayCode(t, receiveTestRelay(t, reply).err, code)
		frame := readTestRelayFrame[deviceRelayCancelFrame](t, device)
		if frame.Type != deviceRelayFrameCancel || frame.Channel != call.Channel || frame.CallID != call.CallID || frame.Reason != reason {
			t.Fatalf("unexpected cancel frame: %+v, want %s for %s", frame, reason, call.CallID)
		}
	}
	denyCancel := func(manager, owner string) {
		t.Helper()
		res, err := h.hubDeviceRelayCancel(manager, owner, cancelRequest)
		if res.Cancelled {
			t.Fatalf("cross-owner cancel (%s, %s) succeeded", manager, owner)
		}
		requireRelayCode(t, err, "permission_denied")
		assertNoRelayFrame(t, device)
	}

	reply, frame := startCall(t.Context(), "ext-owner", "")
	denyCancel("mgr-1", "ext-other")
	denyCancel("mgr-2", "ext-owner")
	if res, err := h.hubDeviceRelayCancel("mgr-1", "ext-owner", cancelRequest); err != nil || !res.Cancelled {
		t.Fatalf("owner cancel: res=%+v err=%v", res, err)
	}
	checkCancel(reply, frame, "user_stop", "cancelled")
	if res, err := h.hubDeviceRelayCancel("mgr-1", "ext-owner", cancelRequest); err != nil || res.Cancelled {
		t.Fatalf("repeat cancel = %+v, err=%v, want cancelled=false", res, err)
	}

	checkReuse := func(owner string, retired deviceRelayCallFrame) {
		t.Helper()
		reply, frame := startCall(t.Context(), owner, "")
		h.onClientMessage(context.Background(), device, testRelaySuccess(retired, `{"value":0}`))
		select {
		case got := <-reply:
			t.Fatalf("late result settled reused public ID for %s: %+v", owner, got)
		default:
		}
		if owner != "ext-owner" {
			denyCancel("mgr-1", "ext-owner")
		}
		h.onClientMessage(t.Context(), device, testRelaySuccess(frame, `{"value":42}`))
		if got := receiveTestRelay(t, reply); got.err != nil || !got.result.Ok || got.result.CallID != publicID || string(got.result.Result) != `{"value":42}` {
			t.Fatalf("unexpected reply after public ID reuse by %s: %+v", owner, got)
		}
	}
	for _, owner := range []string{"ext-owner", "ext-other"} {
		callCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reply, frame = startCall(callCtx, "ext-owner", "")
		cancel()
		checkCancel(reply, frame, "caller_cancelled", "cancelled")
		checkReuse(owner, frame)
		reply, frame = startCall(t.Context(), "ext-owner", `,"timeout_ms":1000`)
		checkCancel(reply, frame, "timeout", "timeout")
		checkReuse(owner, frame)
	}
}

func TestDeviceRelayWireIDs(t *testing.T) {
	h := newTestHub(t)
	device, _ := addTestRelayClient(t, h, "dev_ids", roleFull, false, time.Now())
	h.onDeviceRelayRegister(device, relayRegisterFrame("alpha", "dev_ids", "Device", "android", "1.0", nil))
	rapid.Check(t, func(rt *rapid.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		publicID := wire.DeviceRelayCallID(rapid.StringMatching(`[a-z0-9]{1,20}`).Draw(rt, "public ID"))
		request := fmt.Sprintf(`{"device_id":"dev_ids","channel":"alpha","call_id":%q}`, publicID)
		var retired []wire.DeviceRelayCallID
		for i := range rapid.IntRange(2, 6).Draw(rt, "attempts") {
			owner := fmt.Sprintf("extension-%d", rapid.IntRange(0, 2).Draw(rt, "owner"))
			reply := startTestRelayCall(ctx, h, "mgr", owner, request)
			frame := readTestRelayFrame[deviceRelayCallFrame](rt, device)
			if frame.Type != deviceRelayFrameCall || frame.Channel != "alpha" || frame.CallID == "" || frame.CallID == publicID || slices.Contains(retired, frame.CallID) {
				rt.Fatalf("attempt %d did not get a fresh wire ID", i)
			}
			for range rapid.IntRange(min(1, i), i).Draw(rt, "late result count") {
				old := deviceRelayCallFrame{Channel: frame.Channel, CallID: retired[rapid.IntRange(0, i-1).Draw(rt, "retired attempt")]}
				h.onClientMessage(context.Background(), device, testRelaySuccess(old, `{"retired":true}`))
			}
			result := fmt.Sprintf(`{"attempt":%d}`, i)
			h.onClientMessage(context.Background(), device, testRelaySuccess(frame, result))
			if got := receiveTestRelay(rt, reply); got.err != nil || !got.result.Ok || got.result.CallID != publicID || string(got.result.Result) != result {
				rt.Fatalf("attempt %d returned %+v", i, got)
			}
			retired = append(retired, frame.CallID)
		}
	})
}

func TestDeviceRelayConcurrentCloseAndChurnRace(t *testing.T) {
	h, now := newTestHub(t), time.Now().UTC()
	for round := range 12 {
		devID := fmt.Sprintf("dev_race_%02d", round)
		c, done := addTestRelayClient(t, h, devID, roleFull, false, now.Add(time.Duration(round)*time.Millisecond))
		h.onClientMessage(t.Context(), c, relayRegisterFrame("alpha", devID, "Race", "android", "1.0", map[string]any{"r": round}))
		var wg sync.WaitGroup
		callCtx, callCancel := context.WithCancel(t.Context())
		responderStop := make(chan struct{})
		wg.Go(func() {
			for {
				select {
				case raw := <-c.out:
					var frame deviceRelayCallFrame
					if json.Unmarshal(raw, &frame) == nil && frame.Type == deviceRelayFrameCall {
						h.onClientMessage(t.Context(), c, testRelaySuccess(frame, `{"echo":true}`))
					}
				case <-responderStop:
					return
				}
			}
		})
		for i := range 6 {
			callID := fmt.Sprintf("race_%d_%d", round, i)
			wg.Go(func() {
				_, _ = h.hubDeviceRelayCall(callCtx, "mgr", "ext-race", json.RawMessage(fmt.Sprintf(`{"device_id":%q,"channel":"alpha","call_id":%q,"timeout_ms":5000}`, devID, callID)))
			})
		}
		wg.Go(func() { _, _ = h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"alpha"}`)) })
		wg.Go(func() {
			_, _ = h.hubDeviceRelayCancel("mgr", "ext-race", json.RawMessage(fmt.Sprintf(`{"device_id":%q,"channel":"alpha","call_id":"race_%d_0"}`, devID, round)))
		})
		wg.Go(func() { close(done); h.dropClient(c) })
		callCancel()
		close(responderStop)
		waitTestRelayGroup(t, &wg)
	}
}

func TestDeviceRelayAutoCancelOriginBinding(t *testing.T) {
	h, now := newTestHub(t), time.Now().UTC()
	device, _ := addTestRelayClient(t, h, "dev_origin", roleFull, false, now)
	legacy, _ := addTestRelayClient(t, h, "dev_legacy", roleFull, false, now.Add(time.Second))
	h.onClientMessage(t.Context(), device, []byte(`{"type":"device_relay_register","channel":"alpha","protocol_version":1,"device_id":"dev_origin","device_name":"Origin","origin_binding":{"version":1,"required":true}}`))
	regRelay(h, legacy, "alpha", "dev_legacy")
	origin := &wire.DeviceRelayOriginBinding{Version: 1, ManagerID: "mgr", InstallationID: wire.DeviceRelayInstallationID(strings.Repeat("a", 64)), InstallationGeneration: 7, Channel: "alpha", DeviceID: "dev_origin", Operation: extwire.HubDeviceRelayCall, Scope: extwire.ScopeDeviceRelayPrefix + "alpha", IssuedAt: now, ExpiresAt: now.Add(extwire.DeviceRelayOriginTTL)}
	check := func(target *client, deviceID string, callOrigin *wire.DeviceRelayOriginBinding, cancelCtx, bound bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		timeout, reason, code := `"timeout_ms":1000`, "timeout", "timeout"
		if cancelCtx {
			timeout, reason, code = `"timeout_ms":15000`, "caller_cancelled", "cancelled"
		}
		reply := make(chan relayTestReply, 1)
		go func() {
			res, err := h.hubDeviceRelayCallOrigin(ctx, "mgr", "ext-origin", json.RawMessage(`{"device_id":"`+deviceID+`","channel":"alpha",`+timeout+`}`), callOrigin)
			reply <- relayTestReply{res, err}
		}()
		call := readTestRelayFrame[deviceRelayCallFrame](t, target)
		if (call.OriginBinding != nil) != bound {
			t.Fatalf("call binding = %v, want bound=%v", call.OriginBinding, bound)
		}
		if cancelCtx {
			cancel()
		}
		requireRelayCode(t, receiveTestRelay(t, reply).err, code)
		frame := readTestRelayFrame[deviceRelayCancelFrame](t, target)
		if frame.Type != deviceRelayFrameCancel || frame.CallID != call.CallID || frame.Reason != reason || (frame.OriginBinding != nil) != bound {
			t.Fatalf("cancel frame = %+v, want reason=%s bound=%v", frame, reason, bound)
		}
		if bound && (frame.OriginBinding.Operation != extwire.HubDeviceRelayCancel || frame.OriginBinding.InstallationID != origin.InstallationID || frame.OriginBinding.InstallationGeneration != origin.InstallationGeneration || frame.OriginBinding.ExpiresAt.Sub(frame.OriginBinding.IssuedAt) != extwire.DeviceRelayCancelOriginTTL) {
			t.Fatalf("auto cancel origin = %+v", frame.OriginBinding)
		}
		cancel()
	}
	for _, cancelCtx := range []bool{true, false} {
		check(device, "dev_origin", origin, cancelCtx, true)
		check(legacy, "dev_legacy", nil, cancelCtx, false)
	}
}

func TestDeviceRelayDroppedNewestConnectionDoesNotFallBack(t *testing.T) {
	newHarness := func(t *testing.T, sameDevice bool) (*Hub, *client, *client) {
		t.Helper()
		h, now := newTestHub(t), time.Now().UTC()
		newer, _ := addTestRelayClient(t, h, "dev_drop_new", roleFull, false, now.Add(time.Second))
		regRelay(h, newer, "alpha", "dev_drop_new")
		if sameDevice {
			older, _ := addTestRelayClient(t, h, "dev_drop_new", roleFull, false, now)
			regRelay(h, older, "alpha", "dev_drop_new")
			return h, newer, older
		}
		return h, newer, nil
	}
	for _, sameDevice := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "two-connections"}[sameDevice], func(t *testing.T) {
			h, newest, older := newHarness(t, sameDevice)
			newest.dropped.Store(true) // not closed yet: candidate selection still includes it.
			_, err := h.hubDeviceRelayCall(t.Context(), "mgr", "ext-a", json.RawMessage(`{"device_id":"dev_drop_new","channel":"alpha","call_id":"dr_drop_new","timeout_ms":5000}`))
			requireRelayCode(t, err, "device_disconnected")
			assertNoRelayFrame(t, newest)
			if older != nil {
				assertNoRelayFrame(t, older)
			}
		})
	}
}

func TestDeviceRelayPhoneRegistrationSyncsPresenceWithoutAnotherFrame(t *testing.T) {
	t.Run("discovery simulator order", func(t *testing.T) {
		h, now := newTestHub(t), time.Now().UTC()
		real, _ := addTestRelayClient(t, h, "z_real", roleFull, false, now)
		sim, _ := addTestRelayClient(t, h, "a_sim", roleFull, false, now)
		regRelay(h, real, "alpha", "z_real")
		regRelay(h, sim, "alpha", "a_sim")
		h.onClientMessage(t.Context(), sim, []byte(`{"type":"register_phone","device_id":"a_sim","device_name":"Sim","simulator":true,"tools":[]}`))
		got, err := h.hubDeviceRelayDevices(json.RawMessage(`{"channel":"alpha"}`))
		if err != nil || len(got.Devices) != 2 || got.Devices[0].DeviceID != "z_real" || got.Devices[1].DeviceID != "a_sim" {
			t.Fatalf("phone presence was not used by discovery: %+v err=%v", got, err)
		}
	})

	t.Run("dispatch recency", func(t *testing.T) {
		h, now := newTestHub(t), time.Now().UTC()
		current, _ := addTestRelayClient(t, h, "dev_recency", roleFull, false, now)
		registered, _ := addTestRelayClient(t, h, "dev_recency", roleFull, false, now.Add(-time.Hour))
		regRelay(h, current, "alpha", "dev_recency")
		regRelay(h, registered, "alpha", "dev_recency")
		h.onClientMessage(t.Context(), registered, []byte(`{"type":"register_phone","device_id":"dev_recency","device_name":"Newest","simulator":false,"tools":[]}`))
		reply := startTestRelayCall(t.Context(), h, "mgr", "ext-a", `{"device_id":"dev_recency","channel":"alpha","call_id":"dr_recency","timeout_ms":5000}`)
		frame := readTestRelayFrame[deviceRelayCallFrame](t, registered)
		if frame.Channel != "alpha" {
			t.Fatalf("unexpected frame on newly registered phone: %+v", frame)
		}
		assertNoRelayFrame(t, current)
		h.onClientMessage(context.Background(), registered, testRelaySuccess(frame, `{"ok":true}`))
		if got := receiveTestRelay(t, reply); got.err != nil {
			t.Fatalf("call failed: %v", got.err)
		}
	})
}

func TestDeviceRelayExtensionEntryAndPhoneToolIsolation(t *testing.T) {
	h := newTestHub(t)
	now := time.Now().UTC()
	c := &client{out: make(chan []byte, 8), done: make(chan struct{}), device: "dev_entry", role: roleFull, since: now, activeAt: now}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.attachDeviceRelay(c, "")
	h.mu.Unlock()
	t.Cleanup(func() {
		h.mu.Lock()
		h.detachDeviceRelay(c)
		delete(h.clients, c)
		h.mu.Unlock()
	})
	h.onDeviceRelayRegister(c, relayRegisterFrameForHostTest("alpha"))
	if len(h.phoneTools) != 0 {
		t.Fatalf("relay registration wrote phone tools: %+v", h.phoneTools)
	}

	raw, handled, err := h.extAppCall(t.Context(), "mgr-1", assistantwire.AppCall{
		AppID:  extwire.AppHub,
		Method: extwire.HubDeviceRelayDevices,
		Params: json.RawMessage(`{"extension":"ext-a","request":{"channel":"alpha"}}`),
	})
	if !handled || err != nil {
		t.Fatalf("devices entry: handled=%v err=%v", handled, err)
	}
	var got wire.DeviceRelayDevicesResult
	if json.Unmarshal(raw, &got) != nil || len(got.Devices) != 1 || got.Devices[0].DeviceID != "dev_entry" {
		t.Fatalf("devices entry returned %s: %+v", raw, got)
	}
}

func relayRegisterFrameForHostTest(channel string) []byte {
	raw, _ := json.Marshal(map[string]any{
		"type": "device_relay_register", "channel": channel, "protocol_version": 1,
		"device_id": "dev_entry", "device_name": "Entry", "platform": "android", "app_version": "1.0",
	})
	return raw
}
