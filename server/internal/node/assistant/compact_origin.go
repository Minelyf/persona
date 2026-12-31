package assistant

import (
	sessionassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
)

const compactBoundaryScanPageSize = 2000

// FindCompactBoundary scans transcript pages strictly after afterSeq and
// returns the ID of the first compact boundary (typed metadata or the
// canonical system notice), or "" if none is present yet.
func FindCompactBoundary(afterSeq int, fetchPage func(after, limit int) (items []proto.Item, more bool)) string {
	if fetchPage == nil {
		return ""
	}
	after := afterSeq
	for {
		page, more := fetchPage(after, compactBoundaryScanPageSize)
		for _, it := range page {
			after = max(after, it.Seq)
			if sessionassistant.CompactBoundaryAt(it) {
				return it.ID
			}
		}
		if !more || len(page) == 0 {
			return ""
		}
	}
}

func (c Compactions) beginAutomaticCompact(id string) {
	if c.records == nil {
		return
	}
	f, err := c.source.Transcript(id)
	if err != nil {
		return // No transcript evidence: keep the runtime's own attribution.
	}
	if err := c.source.Refresh(id, f); err != nil {
		return
	}
	end := f.End()
	c.records.BeginAutomaticCompact(id, end.To, end.History)
}

func (c Compactions) finishAutomaticCompact(id string, success bool) {
	if c.records == nil {
		return
	}
	st, _ := c.records.Get(id)
	if !record.PendingAutomaticCompacts(st.AutomaticCompacts()) {
		return
	}
	if success {
		if f, err := c.source.Transcript(id); err == nil {
			// The boundary may have reached stdout before the file watcher read it.
			_ = c.source.Refresh(id, f)
			AutomaticCompactItems(c.records, id, f, nil)
		}
	}
	c.records.FinishAutomaticCompact(id)
}

// AutomaticCompactItems projects the existing auto trigger for every transcript
// reader (pushes, pages and individual items), reusing all clients' localized labels.
func AutomaticCompactItems(rows *record.Store, id string, f *transcript.File, items []proto.Item) []proto.Item {
	if rows == nil || f == nil {
		return items
	}
	history := f.End().History
	st, _ := rows.Get(id)
	for _, r := range st.AutomaticCompacts() {
		if r.Boundary != "" || r.History != history {
			continue
		}
		fetchPage := func(after, limit int) ([]proto.Item, bool) {
			page, more, _ := f.After(after, limit)
			return page, more
		}
		if boundary := FindCompactBoundary(r.AfterSeq, fetchPage); boundary != "" {
			rows.BindAutomaticCompact(id, r.AfterSeq, history, boundary)
		}
	}
	st, _ = rows.Get(id)
	return sessionassistant.TagAutomaticCompactItems(items, st.AutomaticCompacts(), history)
}
