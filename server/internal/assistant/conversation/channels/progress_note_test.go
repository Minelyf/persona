package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSendOnlyProgressCadence(t *testing.T) {
	ctx := t.Context()
	start := time.Unix(1000, 0)
	now := start
	h := &host{ctx: ctx, store: &platformtest.ChannelStore{}}
	clock := func() time.Time { return now }
	b := New(h, clock)
	b.Start(&channel.Run{ID: "run", Channel: im, MachineID: "box", SessionID: "chat", Started: start, Seen: true, ReplyTo: "message", MsgIDs: []string{"input"}}, nil)
	turn, ok := b.Turn("run")
	if !ok {
		t.Fatal("run not followed")
	}
	view := channel.View{ID: im, Source: channel.SourcePlugin, Installed: true, Enabled: true, Kind: channel.KindIM, State: channel.StateConnected}
	var sends int
	call := func(_ context.Context, method string, params, result any) error {
		sends++
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		var msg channel.SendParams
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatal(err)
		}
		want := "Working · " + channel.Duration(i18n.En, now.Sub(start)) + " so far"
		if method != assistantwire.ChannelsSend || msg.Kind != channel.OutNote || msg.ReplyTo != "message" ||
			msg.Ref != fmt.Sprintf("run:0:progress-note:%d", sends) || msg.Text != want ||
			len(msg.Files)+len(msg.Images) != 0 || msg.Ask != nil || msg.WorkPending {
			t.Fatalf("unexpected progress frame %s %s", method, raw)
		}
		if sends == 1 {
			return errors.New("delivery uncertain")
		}
		result.(*channel.SendResult).MessageID = "never-edit"
		return nil
	}
	tick := func(seconds, expected int) {
		t.Helper()
		now = start.Add(time.Duration(seconds) * time.Second)
		p := channelpace.NewProgress(view, turn.Run(), i18n.En, call, t.Logf)
		turn.ShowToolProgress(ctx, p, func(context.Context, *Turn) {})
		if sends != expected || turn.Run().Ext["card"] != "" {
			t.Fatalf("after %ds got %d sends, want %d and no card", seconds, sends, expected)
		}
	}
	tool := func(seq int, id string) proto.Item {
		return proto.Item{Seq: seq, Kind: proto.KindToolUse, Role: "assistant", ToolName: "Read", ToolUseID: id, ToolInput: json.RawMessage(`{"file_path":"private-file"}`)}
	}
	items := []proto.Item{{Seq: 1, Kind: proto.KindText, Role: "user", ClientMsgID: "input"}, tool(2, "a")}
	turn.Read(i18n.En, items)
	b.Writing("box", "chat", "private draft")
	tick(5, 0) // untouched settings
	if err := b.savePrefsLocked(im, prefs{ProgressNotes: true}); err != nil {
		t.Fatal(err)
	}
	tick(6, 1)
	turn.Read(i18n.En, []proto.Item{tool(3, "b"), tool(4, "c")})
	tick(35, 1)
	tick(36, 2)
	// A restart redelivers the transcript, including a duplicate with a fresh sequence.
	b = New(h, clock)
	lost := b.Lost()
	if len(lost) != 1 || !lost[0].Watch() {
		t.Fatal("could not resume run")
	}
	turn = lost[0]
	turn.Read(i18n.En, append(items, tool(3, "b"), tool(4, "c"), tool(5, "a")))
	b.Writing("box", "chat", "another draft")
	tick(66, 2)
	turn.Read(i18n.En, []proto.Item{tool(6, "d")})
	b.prefs[im].ProgressNotes = false
	tick(66, 2)
	b.prefs[im].ProgressNotes = true
	view.Capabilities.Progress = true
	tick(66, 2)
	view.Capabilities.Progress = false
	tick(67, 3)
	for i := range 2 {
		turn.Read(i18n.En, []proto.Item{tool(7+i, fmt.Sprint(i))})
		tick(97+30*i, 4)
	}
}
