package hub

import (
	"context"
	"encoding/json"
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	devicerelay "github.com/nwverse/persona/server/internal/hub/device/relay"
	"github.com/nwverse/persona/server/internal/wireids"
	"net/http"
	"strings"
)

const featureDevicePrefs = "device_prefs_v1"

type devicePrefsHubHost struct{ h *Hub }

func (d devicePrefsHubHost) IsFull(r *http.Request) bool {
	return principalOf(r.Context()).Role == roleFull
}
func (d devicePrefsHubHost) Targets() assistantwire.DevicePrefTargets {
	return d.h.deviceRelay.Targets()
}
func (d devicePrefsHubHost) Relay(c context.Context, r json.RawMessage) (assistantwire.DevicePrefReply, error) {
	return d.h.deviceRelay.Relay(c, r)
}
func (d devicePrefsHubHost) Logf(f string, a ...any) { d.h.logf(f, a...) }

// relayPeer is the core's narrow transport surface. Every method except Queue is safe to call
// without h.mu; Available is the only one that takes it, and the registry calls it after releasing
// its own lock. QueueProjected and Queue are called with registry.mu held and must not take h.mu.
type relayPeer struct{ c *client }

func (p relayPeer) Done() <-chan struct{} { return p.c.done }
func (p relayPeer) Closed() bool {
	c := p.c
	if c.done != nil {
		select {
		case <-c.done:
			return true
		default:
		}
	}
	return c.stopping.Load() || c.dropped.Load()
}
func (p relayPeer) Available() bool {
	h := p.c.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	_, live := h.clients[p.c]
	return live && !h.socketUnavailableLocked(p.c)
}
func (p relayPeer) QueueProjected(raw []byte) bool { return p.c.queueProjected(raw) }
func (p relayPeer) Queue(raw []byte) bool          { return p.c.queue(raw) }

func (h *Hub) attachDeviceRelay(c *client, prefName string) {
	if c.relay != nil {
		return
	}
	full := c.role == roleFull
	c.relay = h.deviceRelay.Attach(relayPeer{c: c}, devicerelay.NewIdentity(
		c.device, prefName, full, strings.HasPrefix(strings.TrimSpace(c.device), "pair_"), c.since, c.activeAt, c.sim))
}

// detachDeviceRelay is called only by dropClient under h.mu. Lock order is h.mu -> registry.mu;
// no registry path calls back into h.mu while holding that lock.
func (h *Hub) detachDeviceRelay(c *client) {
	h.deviceRelay.Detach(c.relay)
}

func (h *Hub) syncDeviceRelayPresence(c *client) {
	h.deviceRelay.SyncPresence(c.relay, c.name, c.since, c.activeAt, c.sim)
}

func (h *Hub) onDeviceRelayRegister(c *client, data []byte) {
	c.mu.Lock()
	platform, version := strings.TrimSpace(c.meta.Platform), strings.TrimSpace(c.meta.Version)
	c.mu.Unlock()
	h.deviceRelay.Register(c.relay, data, platform, version)
}

func (h *Hub) readyDevicePrefs(c *client, data []byte) {
	c.mu.Lock()
	platform := c.meta.Platform
	c.mu.Unlock()
	c.relay.Ready(data, platform)
}

func (h *Hub) deviceRelayDevices(raw json.RawMessage) (wire.DeviceRelayDevicesResult, error) {
	h.mu.Lock()
	primary := h.primaryPhone.CredentialID
	h.mu.Unlock()
	return h.deviceRelay.Devices(raw, primary)
}

func (h *Hub) phoneKnownForRelay(_ wireids.DeviceID, credential string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, reg := range h.phoneTools {
		if reg.CredentialID == credential || reg.DeviceID == credential {
			return true
		}
	}
	return false
}

func clientClosed(c *client) bool {
	if c.done == nil {
		return false
	}
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
