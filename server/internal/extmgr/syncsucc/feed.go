package syncsucc

import (
	"sync"

	"github.com/nwverse/persona/server/internal/connector"
)

// Feeds are the connectors of the installed successor that feed a hub connector, by contribution id. They are in no
// connector registry, so nothing lists, switches or reads them as a source of their own. The zero value has none.
type Feeds struct {
	mu      sync.Mutex
	conns   map[string]connector.Connector
	changed chan struct{}
}

// Set makes c what contribution id gives, nil when its program went.
func (f *Feeds) Set(id string, c connector.Connector) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns == nil {
		f.conns = map[string]connector.Connector{}
	}
	if c == nil {
		delete(f.conns, id)
	} else {
		f.conns[id] = c
	}
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
}

// Get is what contribution id gives now, nil without a program, and a channel that closes at the next Set.
func (f *Feeds) Get(id string) (connector.Connector, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.changed == nil {
		f.changed = make(chan struct{})
	}
	return f.conns[id], f.changed
}
