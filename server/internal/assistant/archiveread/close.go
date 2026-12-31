package archiveread

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// Publication protects the one field updated in place in a published record.
// Structural writes still replace the map. The archive gate serializes writers.
type Publication struct {
	mu      sync.RWMutex
	current atomic.Pointer[map[string]Record]
	unread  atomic.Bool // the records could not be read when they were first wanted
}

// Load identifies the current record set. Hold Read or the archive gate
// while inspecting its members.
func (p *Publication) Load() *map[string]Record { return p.current.Load() }

// Store publishes a new record set while the archive gate is held.
func (p *Publication) Store(records *map[string]Record) { p.current.Store(records) }

// Unread notes that the records could not be read, which err says.
func (p *Publication) Unread(err error) error {
	p.unread.Store(true)
	return err
}

// First publishes the records that were read first. When they could not be read before, late is told, off the caller's goroutine: sessions
// were kept back meanwhile that may have no record (devices.Withholds).
func (p *Publication) First(records *map[string]Record, late func()) {
	p.Store(records)
	if p.unread.Swap(false) {
		go late()
	}
}

// Row is the row the archive as last published has of machine's session, if it has one, and read is false before it has published any. It
// is for those who ask whose chat it is: it says that it is from Orca also when only an earlier record said it (OfOrca). It does not wait
// for the archive gate.
func (p *Publication) Row(machine, session string) (row proto.Session, archived, read bool) {
	defer p.Read()()
	records := p.Load()
	if records == nil {
		return proto.Session{}, false, false
	}
	if row, archived = RowOf(machine, session, *records); archived {
		if rec, _ := LookupRuntimeListID(*records, machine, session); rec.OfOrca() {
			row.SourceKind, row.SourceInstanceID = proto.SourceRuntime, proto.EngineOrca
		}
	}
	return row, archived, true
}

// All is the archive as last published, with no rows and no keys to tell.
func (p *Publication) All() Part {
	defer p.Read()()
	records := p.Load()
	if records == nil {
		return Part{}
	}
	return Part{Publication: p, Records: *records, Of: records}
}

type settingWriter interface {
	PutSetting(context.Context, string, any) error
}

// closeUpdate carries a single fenced member to the settings store. Stores
// without member writes can still serialize the existing JSON document.
type closeUpdate struct {
	pub  *Publication
	rows map[string]Record
	key  string
	next Record
}

func (u closeUpdate) ArchiveClose() (string, time.Time, time.Time) {
	return u.key, u.next.ChangedAt, u.next.ClosedAt
}

func (u closeUpdate) MarshalJSON() ([]byte, error) {
	u.pub.mu.Lock()
	defer u.pub.mu.Unlock()
	old := u.rows[u.key]
	u.rows[u.key] = u.next
	defer func() { u.rows[u.key] = old }()
	return json.Marshal(u.rows)
}

// Close persists a completed close without copying all session records.
// Keep the old record visible during storage I/O, including on failure.
func (p *Publication) Close(ctx context.Context, store settingWriter, setting string, records map[string]Record, key string, at time.Time, writes *atomic.Uint64) error {
	if store == nil {
		return errors.New("no database")
	}
	next := records[key]
	next.ClosedAt = at
	if err := store.PutSetting(ctx, setting, closeUpdate{p, records, key, next}); err != nil {
		return err
	}
	p.mu.Lock()
	next.StampWrite(writes.Add(1))
	records[key] = next
	p.Store(&records)
	p.mu.Unlock()
	return nil
}

// Read protects readers of tails that outlive the gate. A zero projection
// carries no publication, as is also the case for a standalone immutable map.
func (p *Publication) Read() func() {
	if p == nil {
		return func() {}
	}
	p.mu.RLock()
	return p.mu.RUnlock
}
