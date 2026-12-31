package machineops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/localport"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost"
	"github.com/nwverse/persona/server/internal/node/machineops/local/portscan"
	"github.com/nwverse/persona/server/internal/node/screenport"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/streams"
	"github.com/nwverse/persona/server/internal/wireids"
)

// ScreenLinks owns the screen-share link registry and serializes session
// admission with module shutdown so an in-flight port.dial cannot open a link
// after EndAll has switched the module off.
type ScreenLinks struct {
	mu       sync.Mutex
	links    screenport.Links
	machine  wireids.MachineID
	provider *screenProvider
}

func (g *ScreenLinks) Set(links screenport.Links) {
	g.mu.Lock()
	g.endLocked()
	g.links = links
	g.mu.Unlock()
}

// SetMachine follows the authenticated handoff. A different identity needs a fresh selection.
func (g *ScreenLinks) SetMachine(machine wireids.MachineID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.machine != machine && g.provider != nil {
		g.endLocked()
	}
	g.machine = machine
}

// A provider supplies only the RFB endpoint. The host owns the grant, pair,
// session token, routes and shutdown. The context bounds opening, not streaming.
type screenProvider struct {
	dial     func(context.Context) (net.Conn, error)
	lifetime context.Context
	revoke   context.CancelFunc
}

// BindProvider is for the trusted host after owner approval. Only a successful
// binding may be advertised. The returned stop releases exactly that binding.
// Each dial returns a fresh stream. Close must unblock I/O without calling the node.
func (g *ScreenLinks) BindProvider(on func() bool, selected wireids.MachineID, dial func(context.Context) (net.Conn, error)) (stop func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if selected == "" || selected != g.machine || dial == nil || g.provider != nil ||
		g.links == nil || on == nil || !on() || g.links.Len() != 0 {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &screenProvider{dial: dial, lifetime: ctx, revoke: cancel}
	g.provider = p
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.provider == p {
			g.endLocked()
		}
	}, true
}

func (g *ScreenLinks) Raw() screenport.Links {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.links
}

func (g *ScreenLinks) Active(on bool) screenport.Links {
	if !on {
		return nil
	}
	return g.Raw()
}

func (g *ScreenLinks) Open(on func() bool, pair string, conn io.ReadWriteCloser) (io.ReadWriteCloser, bool) {
	return g.open(on, pair, conn, nil)
}

func (g *ScreenLinks) open(on func() bool, pair string, conn io.ReadWriteCloser, source *screenProvider) (io.ReadWriteCloser, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.links == nil || on == nil || !on() || g.provider != source {
		return nil, false
	}
	return g.links.Open(pair, conn), true
}

func (g *ScreenLinks) EndAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.endLocked()
}

func (g *ScreenLinks) endLocked() {
	if g.provider != nil {
		g.provider.revoke()
		g.provider = nil
	}
	if g.links != nil {
		g.links.EndAll()
	}
}

// portDialer owns port.dial stream orchestration and port.probe. The scanner
// supplies the last observed address; stream, screen and input owners supply
// connections and relays.
type portDialer struct {
	Scanner    *PortScanner
	Streams    *streams.Mux
	Links      *ScreenLinks
	ScreenOn   func() bool
	Media      func() screenport.Media
	WrapInput  func(pair string, conn net.Conn) net.Conn
	AwakeWatch func() func()
}

// NewPortDialer builds the local port stream dialer.
func NewPortDialer(scanner *PortScanner, mux *streams.Mux, links *ScreenLinks,
	screenOn func() bool, media func() screenport.Media,
	wrapInput func(string, net.Conn) net.Conn, awakeWatch func() func()) *portDialer {
	return &portDialer{
		Scanner: scanner, Streams: mux, Links: links, ScreenOn: screenOn,
		Media: media, WrapInput: wrapInput, AwakeWatch: awakeWatch,
	}
}

// Snapshot the binding and transport together. Final admission checks the
// same binding again after the potentially blocking dial.
func (d *portDialer) activeLinks() (screenport.Links, *screenProvider) {
	if d.Links == nil || d.ScreenOn == nil {
		return nil, nil
	}
	d.Links.mu.Lock()
	defer d.Links.mu.Unlock()
	if !d.ScreenOn() {
		return nil, nil
	}
	return d.Links.links, d.Links.provider
}

type awakeConn struct {
	net.Conn
	done func()
}

func (c *awakeConn) Close() error {
	c.done()
	return c.Conn.Close()
}

// connect never falls back to a different endpoint when an approved source fails.
// Give the source only a dial deadline and cancellation, without RPC context values.
func (d *portDialer) connect(ctx context.Context, port int, source *screenProvider) (net.Conn, error) {
	if source != nil {
		dialCtx, cancel := context.WithTimeout(source.lifetime, 5*time.Second)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		if dialCtx.Err() == nil && ctx.Err() == nil {
			conn, err := source.dial(dialCtx)
			if err == nil && conn != nil && dialCtx.Err() == nil && ctx.Err() == nil {
				return conn, nil
			}
			if conn != nil {
				_ = conn.Close()
			}
		}
		return nil, &rpc.Error{Code: "session_gone", Message: "the screen session ended"}
	}
	addr := ""
	if d.Scanner != nil {
		if l, ok := d.Scanner.ListedPort(port); ok {
			addr = l.Addr
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := portscan.DialPort(dctx, port, addr)
	if err != nil {
		if d.Scanner != nil {
			d.Scanner.Recheck()
		}
		return nil, &rpc.Error{Code: "port_gone", Message: fmt.Sprintf("nothing is listening on port %d", port)}
	}
	return conn, nil
}

// Dial serves port.dial. Only a paired session can use a bound source.
// Ordinary ports keep the machine-local address found by the scan or loopback.
func (d *portDialer) Dial(ctx context.Context, raw json.RawMessage) (any, error) {
	var p devicewire.PortDial
	if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" || p.Port <= 0 || p.Port > 65535 {
		return nil, errors.New("port.dial: need id and port")
	}
	var links screenport.Links
	var source *screenProvider
	if p.Link && p.Port == termhost.ScreenSharingPort && p.Pair != "" {
		links, source = d.activeLinks()
		if p.Attach {
			return ReattachScreen(ctx, p.ID, p.Pair, false, d.Streams, links)
		}
	}
	conn, err := d.connect(ctx, p.Port, source)
	if err != nil {
		return nil, err
	}
	if err := d.Streams.Open(p.ID); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if p.KeepAwake && d.AwakeWatch != nil {
		conn = &awakeConn{Conn: conn, done: d.AwakeWatch()}
	}
	// Only a login to the native server can authorize local capture or input.
	if source == nil && p.Port == termhost.ScreenSharingPort && p.Pair != "" && d.Media != nil {
		if media := d.Media(); media != nil {
			conn = media.Observe(p.Pair, conn) // follow Screen Sharing's login so screen.dial can bind to it (#3954)
			media.AskPermission(p.Pair, nil)   // once it signs in: macOS asks for the helper's grant, once per version
		}
		if d.WrapInput != nil {
			conn = d.WrapInput(p.Pair, conn)
		} // the phone's scroll records out of the stream, to Persona Input (#7775)
	}
	if links != nil {
		if relay, ok := d.Links.open(d.ScreenOn, p.Pair, conn, source); ok {
			d.Streams.Start(p.ID, relay)
			return map[string]any{"link": 1}, nil
		}
		if source != nil {
			_ = conn.Close()
			err := &rpc.Error{Code: "session_gone", Message: "the screen session ended"}
			d.Streams.Abort(p.ID, err)
			return nil, err
		}
	}
	if tcp, ok := conn.(streams.HalfCloseConn); ok && p.StreamVersion == devicewire.PortStreamHalfCloseV1 {
		d.Streams.StartHalfClose(p.ID, tcp, true)
		return devicewire.PortDialReply{StreamVersion: p.StreamVersion}, nil
	}
	d.Streams.Start(p.ID, conn)
	return map[string]any{}, nil
}

// ReattachScreen rejoins a live screen session's stream for a pair (#6398).
func ReattachScreen(_ context.Context, id, pair string, video bool, mux *streams.Mux, links screenport.Links) (any, error) {
	if links == nil {
		return nil, &rpc.Error{Code: "session_gone", Message: "no live screen session for this pair"}
	}
	session := links.Get(pair)
	if session == nil || (video && !session.HasVideo()) {
		return nil, &rpc.Error{Code: "session_gone", Message: "no live screen session for this pair"}
	}
	if err := mux.Open(id); err != nil {
		return nil, err
	}
	relay, ok := session.Reattach(video)
	if !ok {
		mux.Abort(id, errors.New("the screen session ended"))
		return nil, &rpc.Error{Code: "session_gone", Message: "the screen session ended"}
	}
	mux.Start(id, relay)
	return map[string]any{"link": 1}, nil
}

// Probe serves port.probe: whether anything answers on the port here, and its page title.
func Probe(ctx context.Context, raw json.RawMessage, scanner *PortScanner) (any, error) {
	var p struct {
		Port int `json:"port"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Port <= 0 || p.Port > 65535 {
		return nil, errors.New("port.probe: need a port")
	}
	addr := ""
	if scanner != nil {
		if l, ok := scanner.ListedPort(p.Port); ok {
			addr = l.Addr
		}
	}
	pr := localport.Probe(ctx, p.Port, addr)
	if !pr.HTTP() && pr.Title() == "" {
		// Not HTTP, or nothing there: tell them apart by connecting.
		dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		conn, err := localport.Dial(dctx, p.Port, addr)
		cancel()
		if err != nil {
			return map[string]any{"port": p.Port, "listening": false}, nil
		}
		_ = conn.Close()
	}
	return map[string]any{"port": p.Port, "listening": true, "http": pr.HTTP(), "title": pr.Title()}, nil
}

// WatchPorts runs the scan loop until ctx ends. The root owns the lifecycle and
// supplies pane facts; the scanner owns reuse, caching and probe state.
func WatchPorts(ctx context.Context, scanner *PortScanner, sources PortSources, logf func(string, ...any), changed func()) {
	ticker := time.NewTicker(portscan.PortSweep)
	defer ticker.Stop()
	var last time.Time
	for {
		kicked := false
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-scanner.KickChan():
			kicked = true
			select {
			case <-ctx.Done():
				return
			case <-time.After(max(500*time.Millisecond, time.Until(last.Add(portscan.PortKickGap)))):
			}
		}
		last = time.Now()
		if scanner.Scan(ctx, sources, logf, kicked) && changed != nil {
			changed()
		}
	}
}
