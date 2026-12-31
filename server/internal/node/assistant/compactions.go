package assistant

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	sessionassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
)

// CompactSource supplies the current transcript and manager instructions.
// Never consult the manager for a Codex in-place compaction.
type CompactSource interface {
	Transcript(string) (*transcript.File, error)
	Refresh(string, *transcript.File) error
	CompactInstructions(string) string
}

// Compactions shares the process and record transitions across manual requests,
// input delivery and idle release. No caller holds a process lock across I/O.
type Compactions struct {
	records *record.Store
	cache   *WarmPool
	source  CompactSource
	updates interface{ NotifySessions() }
	logger  *log.Logger
}

func NewCompactions(records *record.Store, cache *WarmPool, source CompactSource, updates interface{ NotifySessions() }, logger *log.Logger) Compactions {
	return Compactions{records: records, cache: cache, source: source, updates: updates, logger: logger}
}

func Automatic(origin []string) bool { return len(origin) > 0 && origin[0] == "auto" }

// Start starts an in-place compaction while assistantLife is held.
// Both the user's request and idle-aware delivery use the same completion reporting.
func (c Compactions) Start(ctx context.Context, p *Process, startedAt time.Time, origin ...string) error {
	id := p.ID()
	if Automatic(origin) {
		c.beginAutomaticCompact(id)
	}
	c.cache.Forget(id)
	p.CompactionAsked(i18n.From(ctx), startedAt)
	c.records.StartCompaction(id, p.StartedWith().Cwd, startedAt)
	c.updates.NotifySessions()
	if err := p.Compact(ctx, func() string { return W122CompactCommand(c.source.CompactInstructions(id)) }); err != nil {
		p.CompactionNotSent()
		c.EndCompaction(id, "\u6ca1\u80fd\u5f00\u59cb\u538b\u7f29\uff1a"+err.Error())
		return err
	}
	c.logger.Printf("assistant %s: compacting in place", shortID(id))
	return nil
}

// HealedOverflow publishes a terminal row after pruning the only turn.
// Clients can observe success even though no process or transcript remains.
func (c Compactions) HealedOverflow(id string, origin []string, settled *SettledCompactions) {
	if Automatic(origin) {
		c.finishAutomaticCompact(id, true)
	}
	now := time.Now().UTC()
	cwd := c.records.HealOnlyOverflow(id, now)
	settled.Settled(id, cwd, time.Now().UTC())
	c.updates.NotifySessions()
	c.logger.Printf("assistant %s: the only turn overflowed context; transcript healed and compaction settled as done", shortID(id))
}

// EndCompaction ends a running compaction: done with no failure, else failed with it.
func (c Compactions) EndCompaction(id, failure string) {
	c.finishAutomaticCompact(id, failure == "")
	if !c.records.FinishCompaction(id, failure) {
		return
	}
	if failure != "" {
		c.logger.Printf("assistant %s: compaction failed: %s", shortID(id), failure)
	}
	c.updates.NotifySessions()
}

func (c Compactions) RunningCompactionStart(id string) (time.Time, bool) {
	st, ok := c.records.Get(id)
	if !ok || st.Compaction() == nil || st.Compaction().State != proto.CompactionRunning {
		return time.Time{}, false
	}
	return st.Compaction().StartedAt, true
}

// NoBoundary handles a Claude result whose compaction produced no boundary.
// Preserve the provider's explanation even when the top-level result is empty.
func (c Compactions) NoBoundary(id string, done agentexec.EndedTurn, isError bool, result string, raw json.RawMessage) {
	var details []string
	_ = json.Unmarshal(raw, &details)
	c.EndCompaction(id, sessionassistant.CompactFailure(i18n.Lang(done.CompactLang), done.CompactCanceled, isError, result, details...))
}
