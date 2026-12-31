package relay

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devicewire"
)

// prefSocket holds an address and outstanding receipts for one live socket, under prefsMu.
// Request IDs are independent from device-relay wire IDs and a dispatched preference query is
// never resent: timeout or disconnect after enqueue is unconfirmed, not a failure to retry.
type prefSocket struct {
	target  assistantwire.DevicePrefTarget
	pending map[devicewire.DevicePrefCallID]chan devicewire.DevicePrefResult
}

// Ready records the preference client kind. Web sockets without a target receive a stable random
// ID for this connection; other platforms keep the authenticated identity behavior they had.
func (c *Connection) Ready(raw []byte, platform string) {
	if c == nil {
		return
	}
	var msg devicewire.DevicePrefReady
	if !allowed(c) || json.Unmarshal(raw, &msg) != nil || !msg.Kind.Valid() {
		return
	}
	c.prefsMu.Lock()
	defer c.prefsMu.Unlock()
	if platform == "web" && c.prefs.target.ID == "" {
		c.prefs.target.ID = devicewire.DevicePrefTargetID(randomHex(12))
		c.prefs.target.Kind = msg.Kind
	}
}

// Receipt settles exactly the request ID issued on this connection.
func (c *Connection) Receipt(raw []byte) {
	if c == nil {
		return
	}
	var msg devicewire.DevicePrefReceipt
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	c.prefsMu.Lock()
	ch := c.prefs.pending[msg.CallID]
	delete(c.prefs.pending, msg.CallID)
	c.prefsMu.Unlock()
	if ch != nil {
		ch <- msg.Result
	}
}

func (r *Registry) connections() []*Connection {
	r.mu.Lock()
	conns := make([]*Connection, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	return conns
}

func (r *Registry) prefClients(yield func(*Connection, assistantwire.DevicePrefTarget) bool) {
	// Availability belongs to the Hub's communication core and takes its lock, so it is checked
	// only after releasing the registry lock. This preserves Hub.mu -> Registry.mu and never the
	// reverse. A connection that detaches after the snapshot simply fails at queue/wait time.
	for _, c := range r.connections() {
		c.prefsMu.Lock()
		target := c.prefs.target
		c.prefsMu.Unlock()
		if target.ID == "" || !c.peer.Available() {
			continue
		}
		select {
		case <-c.peer.Done():
			continue
		default:
		}
		if !yield(c, target) {
			return
		}
	}
}

// Targets lists preference-capable sockets by target ID.
func (r *Registry) Targets() assistantwire.DevicePrefTargets {
	targets := []assistantwire.DevicePrefTarget{}
	r.prefClients(func(_ *Connection, target assistantwire.DevicePrefTarget) bool {
		targets = append(targets, target)
		return true
	})
	slices.SortFunc(targets, func(a, b assistantwire.DevicePrefTarget) int { return strings.Compare(string(a.ID), string(b.ID)) })
	return assistantwire.DevicePrefTargets{Targets: targets}
}

// Relay dispatches one preference query and waits for its own receipt.
func (r *Registry) Relay(ctx context.Context, raw json.RawMessage) (assistantwire.DevicePrefReply, error) {
	var call assistantwire.DevicePrefCall
	if err := json.Unmarshal(raw, &call); err != nil {
		return assistantwire.DevicePrefReply{}, err
	}
	if !call.Query.Key.Valid() || call.Query.Change != nil && (!call.Query.Change.Before.Valid() || !call.Query.Change.After.Valid()) {
		return assistantwire.DevicePrefReply{DevicePrefResult: devicewire.DevicePrefResult{Status: devicewire.DevicePrefStatusInvalid}}, nil
	}
	var targetConn *Connection
	var target assistantwire.DevicePrefTarget
	r.prefClients(func(c *Connection, candidate assistantwire.DevicePrefTarget) bool {
		if candidate.ID == call.Target {
			targetConn, target = c, candidate
			return false
		}
		return true
	})
	if targetConn == nil {
		return assistantwire.DevicePrefReply{DevicePrefResult: devicewire.DevicePrefResult{Status: devicewire.DevicePrefStatusOffline}}, nil
	}
	return assistantwire.DevicePrefReply{Target: target, DevicePrefResult: targetConn.queuePref(ctx, call.Query)}, nil
}

func (c *Connection) queuePref(ctx context.Context, query devicewire.DevicePrefQuery) devicewire.DevicePrefResult {
	unconfirmed := devicewire.DevicePrefResult{Status: devicewire.DevicePrefStatusUnconfirmed}
	offline := devicewire.DevicePrefResult{Status: devicewire.DevicePrefStatusOffline}
	select {
	case <-c.peer.Done():
		return offline
	default:
	}
	if ctx.Err() != nil {
		return unconfirmed
	}
	req := devicewire.DevicePrefRequest{
		Type: devicewire.DevicePrefFrameDevicePrefRequest, CallID: devicewire.DevicePrefCallID(randomHex(12)), Query: query,
	}
	reply := make(chan devicewire.DevicePrefResult, 1)
	c.prefsMu.Lock()
	if c.prefs.pending == nil {
		c.prefs.pending = make(map[devicewire.DevicePrefCallID]chan devicewire.DevicePrefResult)
	}
	c.prefs.pending[req.CallID] = reply
	c.prefsMu.Unlock()
	defer func() {
		c.prefsMu.Lock()
		delete(c.prefs.pending, req.CallID)
		c.prefsMu.Unlock()
	}()
	raw, _ := json.Marshal(req)
	if !c.peer.Queue(raw) {
		return offline
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	select {
	case result := <-reply:
		return result
	case <-c.peer.Done():
	case <-ctx.Done():
	}
	// A disconnect or timeout after dispatch leaves the outcome uncertain. Never resend.
	select {
	case result := <-reply:
		return result
	default:
		return unconfirmed
	}
}
