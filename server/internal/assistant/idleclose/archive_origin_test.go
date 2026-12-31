package idleclose

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/archiveread"
	"github.com/nwverse/persona/server/internal/proto"
)

// However a record is written again, by activity, by the owner or by a close, it goes on saying that its chat was Orca's and whose it is, also
// when its computer lists the chat from its transcript by then. The records that were not written are as they were.
func TestEveryArchiveWriteKeepsWhereTheChatCameFrom(t *testing.T) {
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	kept := proto.Session{MachineID: "mac", SessionID: "chat", SourceKind: proto.SourceRuntime, SourceInstanceID: proto.EngineOrca, UpdatedAt: at}
	kept.SetBot(&proto.BotRef{ID: "b1", Name: "Helper"})
	was := archiveread.Record{Session: archiveread.KeepSession(kept), Archived: true, ChangedAt: at}
	now := proto.Session{MachineID: "mac", SessionID: "chat", UpdatedAt: at.Add(time.Hour)}
	back, _ := BuildArchiveRecord(was, now, now, false, at.Add(time.Hour), nil)
	fence, _, _ := ApplyConfirmationFence(was, true, now, nil, true, at.Add(time.Hour), time.Minute, nil)
	key, other := archiveread.RuntimeListID("mac", "chat"), archiveread.RuntimeListID("mac", "other")
	records := map[string]archiveread.Record{key: was, other: was}
	restored, _ := archiveread.PlanRestores("mac", []proto.Session{now}, records, map[string]bool{}, 1, func() time.Time { return at.Add(time.Hour) })
	for what, rec := range map[string]archiveread.Record{"put back": back, "closed": fence, "at work again": restored[key]} {
		next := map[string]archiveread.Record{key: rec, other: was}
		StampArchiveWrites(records, next, 2)
		got := next[key]
		if !got.OfOrca() || !got.OfBot() || got.Session.SourceKind != "" || !got.Session.UpdatedAt.Equal(now.UpdatedAt) || got.Archived != rec.Archived {
			t.Errorf("%s: %+v", what, got)
		}
		if next[other].Orca {
			t.Errorf("%s: a record that was not written changed: %+v", what, next[other])
		}
	}
}
