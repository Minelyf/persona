// Package relay owns live device channels, their in-flight calls and device-preference receipts.
// It never calls back into the Hub's client lock: the Hub hands over detached connection snapshots
// and a Peer that can only report liveness and enqueue an already encoded frame.
//
//persona:layer application
package relay

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/textfmt"
	"github.com/nwverse/persona/server/internal/wireids"
)

const (
	frameCall   = extwire.DeviceRelayFrameCall
	frameCancel = extwire.DeviceRelayFrameCancel

	maxMetaBytes         = 16 << 10
	maxChannelsPerClient = 16
	maxPayloadBytes      = 512 << 10
	maxResultBytes       = 4 << 20
	maxInFlightPerDevice = 8
	maxInFlightPerExt    = 16
	maxInFlightGlobal    = 128
	defaultTimeoutMs     = 15_000
	minTimeoutMs         = 1_000
	maxTimeoutMs         = 60_000
	seenMaxEntries       = 1024
	maxFieldBytes        = 128
	maxErrorMessageBytes = 4 << 10
)

// Peer is one Hub socket's transport capabilities. Implementations must not take the Hub client
// lock from QueueProjected or Queue: both run while the registry lock is held. Available is called
// outside registry locks and may take the communication core's lock.
type Peer interface {
	Done() <-chan struct{}
	Closed() bool
	Available() bool
	QueueProjected([]byte) bool
	Queue([]byte) bool
}

// Identity is the fixed connection identity. Its fields stay private so the application package
// does not export a mutable record.
type Identity struct {
	deviceID   string
	fullAccess bool
	pairing    bool
	prefName   string
	since      time.Time
	activeAt   time.Time
	simulator  bool
}

// NewIdentity builds one connection identity.
func NewIdentity(deviceID, prefName string, fullAccess, pairing bool, since, activeAt time.Time, simulator bool) Identity {
	return Identity{deviceID: deviceID, prefName: prefName, fullAccess: fullAccess, pairing: pairing, since: since, activeAt: activeAt, simulator: simulator}
}

type channel struct {
	Channel         string
	ProtocolVersion int
	DeviceID        wireids.DeviceID
	DeviceName      string
	Platform        string
	AppVersion      string
	Meta            wire.DeviceRelayMeta
	OriginBinding   *wire.DeviceRelayOriginSupport
	ConnectedSince  time.Time
	LastSeen        time.Time
}

// Connection is the relay-owned part of one socket. Its channel and preference maps are guarded
// by Registry.mu and prefsMu respectively; the activity timestamps are atomic because discovery
// reads them without taking the Hub lock.
type Connection struct {
	peer        Peer
	identity    Identity
	sinceNanos  atomic.Int64
	activeNanos atomic.Int64
	simulator   atomic.Bool
	socketName  atomic.Value // string; desktop/phone registration updates it

	channels map[string]*channel // guarded by Registry.mu

	prefsMu sync.Mutex
	prefs   prefSocket
}

func (c *Connection) syncPresence(name string, since, active time.Time, sim bool) {
	if c == nil {
		return
	}
	if since.IsZero() {
		c.sinceNanos.Store(0)
	} else {
		c.sinceNanos.Store(since.UnixNano())
	}
	if active.IsZero() {
		c.activeNanos.Store(0)
	} else {
		c.activeNanos.Store(active.UnixNano())
	}
	c.simulator.Store(sim)
	c.socketName.Store(name)
}

func presenceTime(nanos int64) time.Time {
	if nanos == 0 {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

func (c *Connection) since() time.Time    { return presenceTime(c.sinceNanos.Load()) }
func (c *Connection) activeAt() time.Time { return presenceTime(c.activeNanos.Load()) }

func (c *Connection) name() string {
	name, _ := c.socketName.Load().(string)
	return strings.TrimSpace(name)
}

func (c *Connection) newer(regA *channel, b *Connection, regB *channel) bool {
	aSince, bSince := c.since(), b.since()
	if !aSince.Equal(bSince) {
		return aSince.After(bSince)
	}
	if regA != nil && regB != nil && !regA.LastSeen.Equal(regB.LastSeen) {
		return regA.LastSeen.After(regB.LastSeen)
	}
	return c.activeAt().After(b.activeAt())
}

// Registry owns all relay channels, discovery recency, in-flight calls and the offline device
// evidence used to distinguish device_offline from device_not_found. Its lock never calls back
// into the Hub.
type Registry struct {
	mu       sync.Mutex
	conns    map[*Connection]struct{}
	seen     map[wireids.DeviceID]bool
	calls    map[string]*pending
	byExt    map[string]int
	byDevice map[wireids.DeviceID]int
}

// Attach creates the relay state for a newly admitted Hub connection. The Hub calls it while
// holding its client-map lock, before any detach; lock order is Hub.mu then Registry.mu.
func (r *Registry) Attach(peer Peer, id Identity) *Connection {
	c := &Connection{peer: peer, identity: id}
	c.prefs.target.Name = id.prefName
	c.syncPresence("", id.since, id.activeAt, id.simulator)
	r.mu.Lock()
	if r.conns == nil {
		r.conns = map[*Connection]struct{}{}
	}
	r.conns[c] = struct{}{}
	r.mu.Unlock()
	return c
}

// Detach withdraws a connection and fails every call bound to it. The Hub calls it under Hub.mu;
// the registry never asks whether the connection is still in the Hub's map.
func (r *Registry) Detach(c *Connection) {
	if c == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.conns[c]; !ok {
		return
	}
	delete(r.conns, c)
	c.channels = nil
	for id, cur := range r.calls {
		if cur.conn == c {
			deliver(cur.ch, wireResult{internalErr: relayErr("device_disconnected", "target device disconnected mid-call")})
			cur.gate.Close()
			r.removeLocked(id)
		}
	}
}

// VerifyOrigin verifies a manager's installation binding with the current bus proof key.
func VerifyOrigin(proofKey, from, extID string, origin *wire.DeviceRelayOriginBinding, proof string) (*wire.DeviceRelayOriginBinding, error) {
	return extwire.VerifyDeviceRelayOrigin(proofKey, from, extID, origin, proof, time.Now())
}

// Done exposes the connection close channel to call waits.
func (c *Connection) Done() <-chan struct{} {
	if c == nil || c.peer == nil {
		return nil
	}
	return c.peer.Done()
}

func connectionDone(peer Peer) bool {
	if peer == nil || peer.Done() == nil {
		return false
	}
	select {
	case <-peer.Done():
		return true
	default:
		return false
	}
}

func allowed(c *Connection) bool {
	return c != nil && c.identity.fullAccess && !c.identity.pairing
}

func deviceID(c *Connection, reg *channel) wireids.DeviceID {
	if id := strings.TrimSpace(c.identity.deviceID); id != "" || reg == nil {
		return wireids.DeviceID(id)
	}
	return wireids.DeviceID(strings.TrimSpace(string(reg.DeviceID)))
}

func matchesDevice(c *Connection, id wireids.DeviceID) bool {
	if wireids.DeviceID(strings.TrimSpace(c.identity.deviceID)) == id {
		return true
	}
	for _, reg := range c.channels {
		if reg != nil && wireids.DeviceID(strings.TrimSpace(string(reg.DeviceID))) == id {
			return true
		}
	}
	return false
}

func (r *Registry) queueLocked(c *Connection, channel string, raw []byte) bool {
	if len(raw) == 0 || c == nil || c.peer == nil || c.peer.Closed() || c.channels[channel] == nil {
		return false
	}
	if _, active := r.conns[c]; !active {
		return false
	}
	return c.peer.QueueProjected(raw)
}

// Register validates and installs one named channel. The caller holds Hub.mu across this call for
// a connection-origin registration, preserving Hub.mu -> Registry.mu.
func (r *Registry) Register(c *Connection, data []byte, helloPlatform, helloVersion string) {
	if !allowed(c) {
		return
	}
	var msg extwire.DeviceRelayRegisterMessage
	if json.Unmarshal(data, &msg) != nil || !extwire.ValidDeviceRelayChannel(msg.Channel) {
		return
	}
	if msg.OriginBinding != nil && msg.OriginBinding.Version < 1 {
		return
	}
	originSupport := extwire.DeviceRelayNegotiatedSupport(msg.OriginBinding, msg.ProtocolVersion)
	meta, err := extwire.NormalizeDeviceRelayObject(json.RawMessage(msg.Meta), maxMetaBytes, false)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, active := r.conns[c]; !active || connectionDone(c.peer) {
		return
	}
	rawDeviceID := cmp.Or(strings.TrimSpace(c.identity.deviceID), strings.TrimSpace(string(msg.DeviceID)))
	if rawDeviceID == "" || len(rawDeviceID) > maxFieldBytes {
		return
	}
	id := wireids.DeviceID(rawDeviceID)
	if c.channels == nil {
		c.channels = map[string]*channel{}
	}
	prev := c.channels[msg.Channel]
	if prev == nil && len(c.channels) >= maxChannelsPerClient {
		return
	}
	connectedSince := now
	if prev != nil && !prev.ConnectedSince.IsZero() {
		connectedSince = prev.ConnectedSince
	} else if since := c.since(); !since.IsZero() {
		connectedSince = since.UTC()
	}
	c.channels[msg.Channel] = &channel{
		Channel:         msg.Channel,
		ProtocolVersion: max(1, msg.ProtocolVersion),
		DeviceID:        id,
		DeviceName:      textfmt.ClipBytes(cmp.Or(strings.TrimSpace(msg.DeviceName), c.name(), rawDeviceID), maxFieldBytes),
		Platform:        textfmt.ClipBytes(cmp.Or(strings.TrimSpace(msg.Platform), helloPlatform), maxFieldBytes),
		AppVersion:      textfmt.ClipBytes(cmp.Or(strings.TrimSpace(msg.AppVersion), helloVersion), maxFieldBytes),
		Meta:            wire.DeviceRelayMeta(meta),
		OriginBinding:   originSupport,
		ConnectedSince:  connectedSince,
		LastSeen:        now,
	}
	if r.seen == nil {
		r.seen = map[wireids.DeviceID]bool{}
	}
	if len(r.seen) >= seenMaxEntries && !r.seen[id] {
		clear(r.seen)
	}
	r.seen[id] = true
}

// Unregister removes one channel and fails calls bound to it.
func (r *Registry) Unregister(c *Connection, data []byte) {
	if !allowed(c) {
		return
	}
	var msg extwire.DeviceRelayUnregisterMessage
	if json.Unmarshal(data, &msg) != nil || !extwire.ValidDeviceRelayChannel(msg.Channel) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(c.channels, msg.Channel)
	r.failCallsLocked(c, msg.Channel, "channel_unavailable", "relay channel unregistered on target device")
}

// Result claims a device answer by internal wire ID, actual connection and channel.
func (r *Registry) Result(c *Connection, data []byte) {
	if !allowed(c) {
		return
	}
	var msg extwire.DeviceRelayResultMessage
	if json.Unmarshal(data, &msg) != nil || !extwire.ValidDeviceRelayChannel(msg.Channel) {
		return
	}
	wireID := wire.DeviceRelayCallID(strings.TrimSpace(string(msg.CallID)))
	if wireID == "" {
		return
	}
	trimmed := bytes.TrimSpace(json.RawMessage(msg.Result))
	var answer wireResult
	if len(trimmed) > maxResultBytes {
		answer.internalErr = relayErr("response_too_large", "device relay result exceeds 4 MiB limit")
	} else {
		answer.OK = msg.OK
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			answer.Result = wire.DeviceRelayResult(bytes.Clone(trimmed))
		}
		if msg.Error != nil {
			answer.Error = &wire.DeviceRelayError{
				Code:    textfmt.ClipBytes(strings.TrimSpace(msg.Error.Code), maxFieldBytes),
				Message: textfmt.ClipBytes(strings.TrimSpace(msg.Error.Message), maxErrorMessageBytes),
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for publicID, cur := range r.calls {
		if cur.wireID == wireID && cur.conn == c && cur.channel == msg.Channel {
			deliver(cur.ch, answer)
			cur.gate.Close()
			r.removeLocked(publicID)
			if reg := c.channels[msg.Channel]; reg != nil {
				reg.LastSeen = time.Now().UTC()
			}
			break
		}
	}
}

func (r *Registry) removeLocked(publicID string) *pending {
	cur := r.calls[publicID]
	if cur == nil {
		return nil
	}
	delete(r.calls, publicID)
	if n := r.byExt[cur.owner] - 1; n <= 0 {
		delete(r.byExt, cur.owner)
	} else {
		r.byExt[cur.owner] = n
	}
	if n := r.byDevice[cur.deviceID] - 1; n <= 0 {
		delete(r.byDevice, cur.deviceID)
	} else {
		r.byDevice[cur.deviceID] = n
	}
	return cur
}

func (r *Registry) failCallsLocked(c *Connection, channel, code, message string) {
	for id, cur := range r.calls {
		if cur.conn != c || (channel != "" && cur.channel != channel) {
			continue
		}
		deliver(cur.ch, wireResult{internalErr: relayErr(code, message)})
		cur.gate.Close()
		r.removeLocked(id)
	}
}

type candidate struct {
	conn *Connection
	reg  channel
	sim  bool
	dev  wire.DeviceRelayDevice
}

// Devices lists the newest registered connection per device and channel.
func (r *Registry) Devices(raw json.RawMessage, primaryCredential string) (wire.DeviceRelayDevicesResult, error) {
	var p wire.DeviceRelayDevicesParams
	if err := extwire.DecodeStrictDeviceRelayJSON(raw, &p); err != nil {
		return wire.DeviceRelayDevicesResult{}, relayErr("invalid_params", err.Error())
	}
	if !extwire.ValidDeviceRelayChannel(p.Channel) {
		return wire.DeviceRelayDevicesResult{}, relayErr("invalid_params", "invalid channel")
	}
	r.mu.Lock()
	best := map[wireids.DeviceID]*candidate{}
	for c := range r.conns {
		if connectionDone(c.peer) || !allowed(c) {
			continue
		}
		reg := c.channels[p.Channel]
		id := deviceID(c, reg)
		if reg == nil || id == "" {
			continue
		}
		if prev := best[id]; prev != nil && !c.newer(reg, prev.conn, &prev.reg) {
			continue
		}
		regCopy := *reg
		credID := strings.TrimSpace(c.identity.deviceID)
		best[id] = &candidate{
			conn: c, reg: regCopy, sim: c.simulator.Load(),
			dev: wire.DeviceRelayDevice{
				DeviceID: wire.DeviceRelayDeviceID(id), CredentialID: wire.DeviceRelayCredentialID(credID), Name: regCopy.DeviceName,
				Platform: regCopy.Platform, AppVersion: regCopy.AppVersion,
				Online: true, Primary: primaryCredential != "" && credID == primaryCredential,
				Channel: regCopy.Channel, ProtocolVersion: regCopy.ProtocolVersion,
				OriginBinding: regCopy.OriginBinding,
				Meta:          wire.DeviceRelayMeta(bytes.Clone(json.RawMessage(regCopy.Meta))), ConnectedSince: regCopy.ConnectedSince.UTC(), LastSeen: regCopy.LastSeen.UTC(),
			},
		}
	}
	r.mu.Unlock()

	list := make([]*candidate, 0, len(best))
	for _, cand := range best {
		list = append(list, cand)
	}
	sort.Slice(list, func(i, j int) bool {
		return extwire.DeviceRelayDeviceLess(list[i].sim, list[j].sim, list[i].dev, list[j].dev)
	})
	devices := make([]wire.DeviceRelayDevice, len(list))
	for i, cand := range list {
		devices[i] = cand.dev
	}
	return wire.DeviceRelayDevicesResult{Devices: devices}, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SyncPresence mirrors the recency and simulator values the Hub updates under its client lock.
// The values are atomics, so this never takes the registry lock.
func (r *Registry) SyncPresence(c *Connection, name string, since, active time.Time, sim bool) {
	c.syncPresence(name, since, active, sim)
}

func relayErr(code, msg string) *rpc.Error { return &rpc.Error{Code: code, Message: msg} }
