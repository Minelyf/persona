package assistant

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/compaction"
	"github.com/nwverse/persona/server/internal/compaction/discussion"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
)

// Checkpoints saves evidence only against the incarnation that produced it.
type Checkpoints struct {
	records *record.Store
	dir     string
	logger  *log.Logger
}

func NewCheckpoints(records *record.Store, dir string, logger *log.Logger) Checkpoints {
	return Checkpoints{records: records, dir: dir, logger: logger}
}

// Publish only to the session that supplied the transcript. The file stripe
// serializes hook and idle captures, including the state writer notification.
func (c Checkpoints) capture(ctx context.Context, id string, st record.View, locate func(context.Context, string) string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	path := locate(ctx, id)
	if ctx.Err() != nil || path == "" {
		return false
	}
	var prior string
	load := func() string {
		current, _ := c.records.Get(id)
		prior = current.DiscussionLedger()
		return prior
	}
	save := func(record string) bool {
		return c.records.RecordDiscussion(ctx, id, prior, record, st.Incarnation())
	}
	return compaction.CaptureSession(ctx, c.dir, id, path, st.CompactProfile(), load, save)
}

// PreCompact must not scan a discussion on behalf of a different socket.
func (c Checkpoints) PreCompact(ctx context.Context, id string, st record.View, owns func(string) bool, locate func(context.Context, string) string) any {
	if st.CompactProfile() == compaction.Discussion() && (owns == nil || !owns(id)) {
		return nil
	}
	if !compaction.CaptureForHook(ctx, func(scan context.Context) bool { return c.capture(scan, id, st, locate) }) {
		c.logger.Printf("pre-compaction checkpoint unavailable")
	}
	current, ok := c.records.Get(id)
	if ok && st.CompactProfile() == compaction.Discussion() && current.CompactProfile() == st.CompactProfile() && current.Guest() == nil && !current.SegmentRetired() && current.Incarnation() == st.Incarnation() {
		return discussion.HookOutput(id, current.DiscussionLedger())
	}
	return nil
}

// RecoveryBlock discards a stale recovery even when the hub prefetched
// it before an idle compaction. Only a matching receipt may be acknowledged.
func RecoveryBlock(st record.View, block, id, recovery string) (string, string, string) {
	if id == "" || st.RecoveryPending() != id {
		return block, "", ""
	}
	if recovery != "" {
		block = strings.TrimSpace(block + "\n\n" + recovery)
	}
	return block, id, recovery
}

func needsSummary(st record.View) bool {
	return st.CompactProfile().Known() || st.IsMain() || st.IsLeader() || st.TaskID() != ""
}

// IdleSummary looks up instructions before re-reading the profile: the
// manager's answer may have changed it. A discussion requires evidence,
// including when its command has no instructions.
func (c Checkpoints) IdleSummary(ctx context.Context, id string, st record.View, source CompactSource, locate func(context.Context, string) string) string {
	if !needsSummary(st) {
		return ""
	}
	command := W122CompactCommand(source.CompactInstructions(id))
	fresh, _ := c.records.Get(id)
	if !needsSummary(fresh) || (fresh.CompactProfile() == compaction.Discussion() && !c.capture(ctx, id, fresh, locate)) {
		return ""
	}
	return command
}

// SendIdle publishes the claim before the write. The reaper revalidates
// process membership immediately before BeginIdleCompaction.
func (c Compactions) SendIdle(p *Process, st record.View, startedAt time.Time, command string, tokens int) error {
	id := p.ID()
	if st.IsMain() || st.IsLeader() {
		c.beginAutomaticCompact(id)
	}
	c.records.StartIdleCompaction(id, startedAt)
	c.updates.NotifySessions()
	if err := p.WriteCompact(command); err != nil {
		c.logger.Printf("assistant %s: compact: %v", shortID(id), err)
		c.EndCompaction(id, "\u6ca1\u80fd\u5f00\u59cb\u538b\u7f29\uff1a"+err.Error())
		return err
	}
	c.logger.Printf("assistant %s: idle with %d tokens in context, compacting before letting it go", shortID(id), tokens)
	return nil
}
