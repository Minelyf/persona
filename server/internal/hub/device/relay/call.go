package relay

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/wireids"
)

type wireResult struct {
	OK          bool
	Result      wire.DeviceRelayResult
	Error       *wire.DeviceRelayError
	internalErr *rpc.Error
}

type pending struct {
	wireID   wire.DeviceRelayCallID
	owner    string
	channel  string
	deviceID wireids.DeviceID
	origin   *wire.DeviceRelayOriginBinding
	conn     *Connection
	ch       chan wireResult
	gate     extwire.DeviceRelayCallGate
}

type callFrame = extwire.DeviceRelayCallFrame
type cancelFrame = extwire.DeviceRelayCancelFrame

func deliver(ch chan wireResult, res wireResult) {
	select {
	case ch <- res:
	default:
	}
}

func readResult(ch <-chan wireResult) (wireResult, bool) {
	select {
	case res := <-ch:
		return res, true
	default:
		return wireResult{}, false
	}
}

func marshalCancel(channel string, callID wire.DeviceRelayCallID, reason string, origin *wire.DeviceRelayOriginBinding) []byte {
	b, err := json.Marshal(cancelFrame{Type: frameCancel, Channel: channel, CallID: callID, Reason: reason, OriginBinding: origin})
	if err != nil {
		return nil
	}
	return b
}

// finishLocked closes the gate and removes a call at most once.
func (r *Registry) finishLocked(publicID string, cur *pending) {
	cur.gate.Close()
	if r.calls[publicID] == cur {
		r.removeLocked(publicID)
	}
}

// dispatch rechecks the exact connection generation, channel, pending identity and cancellation
// state while holding the registry lock, and performs the non-blocking enqueue in that same
// protected operation. There is deliberately no lookup by device ID between check and enqueue.
func (r *Registry) dispatch(ctx context.Context, publicID string, cur *pending, frame callFrame) error {
	raw, err := json.Marshal(frame)
	if err != nil {
		return relayErr("internal_error", "failed to encode device relay call")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var fail error
	if res, ok := readResult(cur.ch); ok && res.internalErr != nil {
		fail = res.internalErr
	} else if r.calls[publicID] != cur {
		fail = relayErr("cancelled", "device relay call cancelled")
	} else if _, active := r.conns[cur.conn]; !active || cur.conn.peer.Closed() {
		fail = relayErr("device_disconnected", "target device disconnected mid-call")
	} else if cur.conn.channels[cur.channel] == nil {
		fail = relayErr("channel_unavailable", "relay channel unregistered on target device")
	} else if ctx.Err() != nil {
		fail = relayErr("cancelled", "device relay call cancelled")
	} else {
		switch cur.gate.Dispatch(func() bool { return r.queueLocked(cur.conn, cur.channel, raw) }) {
		case extwire.DeviceRelayWithdrawn:
			fail = relayErr("cancelled", "device relay call cancelled")
		case extwire.DeviceRelayQueueFull:
			fail = relayErr("device_disconnected", "target device outbound queue full")
		}
	}
	if fail != nil {
		r.finishLocked(publicID, cur)
	}
	return fail
}

func (r *Registry) wait(ctx context.Context, publicID string, cur *pending, timeoutMs int, originSupport *wire.DeviceRelayOriginSupport) (wire.DeviceRelayCallResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	settle := func(res wireResult) (wire.DeviceRelayCallResult, error) {
		if res.internalErr != nil {
			return wire.DeviceRelayCallResult{}, res.internalErr
		}
		return wire.DeviceRelayCallResult{CallID: wire.DeviceRelayCallID(publicID), DeviceID: wire.DeviceRelayDeviceID(cur.deviceID), Channel: cur.channel, Ok: res.OK, Result: res.Result, Error: res.Error}, nil
	}
	if res, ok := readResult(cur.ch); ok {
		return settle(res)
	}
	select {
	case res := <-cur.ch:
		return settle(res)
	case <-cur.conn.Done():
		if res, ok := readResult(cur.ch); ok {
			return settle(res)
		}
		r.mu.Lock()
		if res, ok := readResult(cur.ch); ok {
			r.mu.Unlock()
			return settle(res)
		}
		r.finishLocked(publicID, cur)
		r.mu.Unlock()
		return wire.DeviceRelayCallResult{}, relayErr("device_disconnected", "target device disconnected mid-call")
	case <-callCtx.Done():
		if res, ok := readResult(cur.ch); ok {
			return settle(res)
		}
		reason, code, msg := extwire.DeviceRelayCancelOutcome(ctx.Err(), callCtx.Err())
		raw := marshalCancel(cur.channel, cur.wireID, reason, extwire.DeviceRelayAutoCancelOrigin(cur.origin, originSupport, extwire.DeviceRelayCancelOriginTTL))
		r.mu.Lock()
		if res, ok := readResult(cur.ch); ok {
			r.mu.Unlock()
			return settle(res)
		}
		cur.gate.Cancel(func() { r.queueLocked(cur.conn, cur.channel, raw) })
		r.finishLocked(publicID, cur)
		r.mu.Unlock()
		return wire.DeviceRelayCallResult{}, relayErr(code, msg)
	}
}

// Call selects a target, reserves one in-flight slot and waits for its result.
func (r *Registry) Call(ctx context.Context, from, extID string, raw json.RawMessage, origin *wire.DeviceRelayOriginBinding, phoneKnown func(wireids.DeviceID, string) bool) (wire.DeviceRelayCallResult, error) {
	p, err := extwire.ParseDeviceRelayCallParams(raw, origin, maxFieldBytes, defaultTimeoutMs, minTimeoutMs, maxTimeoutMs, maxPayloadBytes)
	if err != nil {
		return wire.DeviceRelayCallResult{}, err
	}
	rawDeviceID, deviceIDValue, timeoutMs, deadlineMs, payload, publicID := string(p.DeviceID), p.DeviceID, p.TimeoutMs, p.DeadlineMs, p.Payload, string(p.CallID)
	if publicID == "" {
		publicID = "dr_" + randomHex(8)
	}
	if ctx.Err() != nil {
		return wire.DeviceRelayCallResult{}, relayErr("cancelled", "device relay call cancelled")
	}
	owner := extwire.BoundDeviceRelayOwner(from, extID, origin)
	wireID := wire.DeviceRelayCallID("dr_" + randomHex(16))

	r.mu.Lock()
	var target *Connection
	var targetReg *channel
	connectedNoChannel := false
	for c := range r.conns {
		if connectionDone(c.peer) || !allowed(c) || !matchesDevice(c, deviceIDValue) {
			continue
		}
		reg := c.channels[p.Channel]
		if reg == nil {
			connectedNoChannel = true
			continue
		}
		if target == nil || c.newer(reg, target, targetReg) {
			target, targetReg = c, reg
		}
	}
	if target == nil {
		seenOffline := r.seen[deviceIDValue]
		r.mu.Unlock()
		// phoneKnown is a Hub-core lookup and must run without registry.mu: the only permitted
		// lock direction is h.mu -> registry.mu.
		knownOffline := seenOffline || phoneKnown(deviceIDValue, rawDeviceID)
		if connectedNoChannel {
			return wire.DeviceRelayCallResult{}, relayErr("channel_unavailable", "target device is connected but channel is not registered")
		}
		if knownOffline {
			return wire.DeviceRelayCallResult{}, relayErr("device_offline", "target device is not currently connected")
		}
		return wire.DeviceRelayCallResult{}, relayErr("device_not_found", "target device not found")
	}
	forwardOrigin, bindErr := extwire.AuthorizeDeviceRelayCall(targetReg.OriginBinding, p.OriginBinding, origin != nil)
	if bindErr != nil {
		r.mu.Unlock()
		return wire.DeviceRelayCallResult{}, bindErr
	}
	frameOrigin := extwire.DeviceRelayFrameOriginWhen(origin, forwardOrigin, time.Duration(deadlineMs)*time.Millisecond)
	originSupport := targetReg.OriginBinding
	if _, dup := r.calls[publicID]; dup {
		r.mu.Unlock()
		return wire.DeviceRelayCallResult{}, relayErr("invalid_params", "duplicate in-flight call_id")
	}
	if len(r.calls) >= maxInFlightGlobal || r.byExt[owner] >= maxInFlightPerExt || r.byDevice[deviceIDValue] >= maxInFlightPerDevice {
		r.mu.Unlock()
		return wire.DeviceRelayCallResult{}, relayErr("busy", "device relay concurrency limit reached")
	}
	ch := make(chan wireResult, 1)
	cur := &pending{wireID: wireID, owner: owner, channel: p.Channel, deviceID: deviceIDValue, origin: origin, conn: target, ch: ch}
	if r.calls == nil {
		r.calls = map[string]*pending{}
	}
	if r.byExt == nil {
		r.byExt = map[string]int{}
	}
	if r.byDevice == nil {
		r.byDevice = map[wireids.DeviceID]int{}
	}
	r.calls[publicID] = cur
	r.byExt[owner]++
	r.byDevice[deviceIDValue]++
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.finishLocked(publicID, cur)
		r.mu.Unlock()
	}()

	if err := r.dispatch(ctx, publicID, cur, callFrame{Type: frameCall, Channel: p.Channel, CallID: cur.wireID, DeadlineMs: deadlineMs, OriginBinding: frameOrigin, Payload: payload}); err != nil {
		return wire.DeviceRelayCallResult{}, err
	}
	return r.wait(ctx, publicID, cur, timeoutMs, originSupport)
}

// Cancel validates ownership, device, channel and origin binding before withdrawing a call.
func (r *Registry) Cancel(from, extID string, raw json.RawMessage, origin *wire.DeviceRelayOriginBinding) (wire.DeviceRelayCancelResult, error) {
	p, err := extwire.ParseDeviceRelayCancelParams(raw, origin, maxFieldBytes)
	if err != nil {
		return wire.DeviceRelayCancelResult{}, err
	}
	deviceIDValue, publicID, reason := p.DeviceID, string(p.CallID), p.Reason
	owner := extwire.BoundDeviceRelayOwner(from, extID, origin)

	r.mu.Lock()
	cur := r.calls[publicID]
	if cur == nil || (cur.owner == owner && (cur.deviceID != deviceIDValue || cur.channel != p.Channel)) {
		r.mu.Unlock()
		return wire.DeviceRelayCancelResult{Cancelled: false}, nil
	}
	if cur.owner != owner {
		r.mu.Unlock()
		return wire.DeviceRelayCancelResult{Cancelled: false}, relayErr("permission_denied", "cannot cancel another extension's relay call")
	}
	var originSupport *wire.DeviceRelayOriginSupport
	if targetReg := cur.conn.channels[p.Channel]; targetReg != nil {
		originSupport = targetReg.OriginBinding
	}
	forwardOrigin, bindErr := extwire.AuthorizeDeviceRelayCancel(originSupport, p.OriginBinding, cur.origin != nil, origin != nil)
	if bindErr != nil {
		r.mu.Unlock()
		return wire.DeviceRelayCancelResult{Cancelled: false}, bindErr
	}
	frameOrigin := extwire.DeviceRelayFrameOriginWhen(origin, forwardOrigin, extwire.DeviceRelayCancelOriginTTL)
	cancelWireID := cur.wireID
	r.mu.Unlock()

	cancelRaw := marshalCancel(p.Channel, cancelWireID, reason, frameOrigin)
	r.mu.Lock()
	if r.calls[publicID] != cur {
		r.mu.Unlock()
		return wire.DeviceRelayCancelResult{Cancelled: false}, nil
	}
	deliver(cur.ch, wireResult{internalErr: relayErr("cancelled", "device relay call cancelled")})
	cur.gate.Cancel(func() { r.queueLocked(cur.conn, p.Channel, cancelRaw) })
	r.removeLocked(publicID)
	r.mu.Unlock()
	return wire.DeviceRelayCancelResult{Cancelled: true}, nil
}
