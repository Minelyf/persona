package assistant

import (
	"os"

	"github.com/nwverse/persona/server/internal/compaction"
	sessionassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
	"github.com/nwverse/persona/server/internal/transcript"
)

// HandoffPageLimit is how many messages the handoff reads from a
// transcript page or runtime item page.
const HandoffPageLimit = 400

// compactGoneMessage is the refusal shown when a handoff target has
// no transcript path. The literal stays byte-identical to the root message.
const compactGoneMessage = "\u8fd9\u4e2a\u5bf9\u8bdd\u7684\u8bb0\u5f55\u5df2\u7ecf\u4e0d\u5728\u4e86"

// FileHandoff reads what a new main conversation should know of
// conversation id (docs/assistant/assistant.md "New main chat"): the latest
// compaction summary and the messages after it, the newest last. Without the
// recent messages of its background rounds when skipBackground
// (assistant.main_handoff_skips_background).
func FileHandoff(d CompactSource, id, path string, skipBackground bool) (sessionassistant.Handoff, error) {
	if path == "" {
		return sessionassistant.Handoff{}, Refusal("gone", compactGoneMessage, "")
	}
	r, err := os.Open(path)
	if err != nil {
		return sessionassistant.Handoff{}, err
	}
	summary, at := compaction.LastSummary(r)
	_ = r.Close()
	f, err := d.Transcript(id)
	if err != nil {
		return sessionassistant.Handoff{}, err
	}
	_ = d.Refresh(id, f)
	page, _, _ := f.Page(0, HandoffPageLimit)
	return sessionassistant.Handoff{
		Summary: textfmt.ClipHandoffSummaryBytes(summary, textfmt.HandoffSummaryMaxBytes),
		Recent:  sessionassistant.RecentTurns(page, at, skipBackground),
	}, nil
}

// RuntimeHandoff keeps the items after the latest local checkpoint.
func RuntimeHandoff(items []proto.Item, h CompactHistory, skipBackground bool) sessionassistant.Handoff {
	var summary string
	var after int
	if h != nil {
		summary = textfmt.ClipHandoffSummaryBytes(h.CheckpointSummary(), textfmt.HandoffSummaryMaxBytes)
		if summary != "" {
			after = h.CheckpointSeq()
			if h.CheckpointSeqLatest() {
				for _, it := range items {
					if it.Compact != nil || (it.Kind == proto.KindNotice && it.Text == transcript.CompactedNotice) {
						after = max(after, it.Seq)
					}
				}
			}
		}
	}
	return sessionassistant.Handoff{
		Summary: summary,
		Recent:  sessionassistant.RecentTurns(items, after, skipBackground),
	}
}

type CompactHistory interface {
	CheckpointSummary() string
	CheckpointSeq() int
	CheckpointSeqLatest() bool
}

// HandoffReference reports only an existing regular file, never its contents.
func HandoffReference(native, path string) (string, string) {
	if path == "" {
		return native, ""
	}
	f, err := os.Open(path)
	if err != nil {
		return native, ""
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return native, ""
	}
	return native, path
}
