package assistant

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/compaction"
	"github.com/nwverse/persona/server/internal/compat"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record/recordtest"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record/recordwire"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
)

type compactStdin struct {
	strings.Builder
	closed int
	wrote  chan struct{}
}

func (s *compactStdin) Write(line []byte) (int, error) {
	n, err := s.Builder.Write(line)
	if s.wrote != nil && strings.Contains(string(line), `"content":"/compact"`) {
		s.wrote <- struct{}{}
	}
	return n, err
}
func (s *compactStdin) Close() error       { s.closed++; return nil }
func (s *compactStdin) counts() (int, int) { return s.closed, s.Len() }

type discussionChat struct {
	Compactions
	paths     Checkpoints
	processes Owner
	dir, file string
}

func newDiscussionChat(t *testing.T) *discussionChat {
	t.Helper()
	n := &discussionChat{dir: t.TempDir()}
	n.paths = NewCheckpoints(recordtest.New(nil), n.dir, log.Default())
	n.Compactions = NewCompactions(n.paths.records, NewWarmPool(), n, n, n.paths.logger)
	return n
}
func (n *discussionChat) CompactInstructions(id string) string {
	v, _ := n.records.Get(id)
	return v.CompactInstructions()
}
func (n *discussionChat) NotifySessions() {}
func (n *discussionChat) Transcript(string) (*transcript.File, error) {
	if n.file == "" {
		return nil, os.ErrNotExist
	}
	return transcript.NewFile(n.file), nil
}
func (n *discussionChat) Refresh(_ string, f *transcript.File) error {
	_, err := f.Refresh()
	return err
}
func (n *discussionChat) locate(context.Context, string) string { return n.file }
func (n *discussionChat) pre(t *testing.T, id string, owns func(string) bool) any {
	t.Helper()
	st, _ := n.records.Get(id)
	return n.paths.PreCompact(t.Context(), id, st, owns, n.locate)
}
func (n *discussionChat) transcript(t *testing.T, id, line string) string {
	t.Helper()
	n.file = filepath.Join(t.TempDir(), id+".jsonl")
	if err := os.WriteFile(n.file, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return n.file
}
func (n *discussionChat) idle(t *testing.T, p *Process) {
	t.Helper()
	id := p.ID()
	st, _ := n.records.Get(id)
	command := n.paths.IdleSummary(t.Context(), id, st, n, n.locate)
	now := time.Now().UTC()
	if command == "" {
		if n.processes.ReleaseIdle(id, p, now, false, false, true).LetGo() {
			n.processes.Take(id)
			p.Stop()
		}
		return
	}
	tokens, begun := p.BeginIdleCompaction(now)
	if !begun {
		t.Fatal("not idle")
	}
	if err := n.SendIdle(p, st, now, command, tokens); err != nil {
		t.Fatal(err)
	}
}
func idleClaude(id string, buf *compactStdin) *Process {
	return NewProcess(agentexec.ProcessStart{ID: agentexec.SessionID(id), Agent: "claude", Stdin: buf, Cmd: &exec.Cmd{}, LastActive: time.Now().Add(-2 * IdleTimeout), CompactIdleAt: 300000}, agentexec.ProcessRun{Context: 300000}, modelswitch.Execution{}, nil)
}

func TestCompactIdleRequiresDiscussionCheckpoint(t *testing.T) {
	n := newDiscussionChat(t)
	const id = "11111111-2222-3333-4444-555555555555"
	recordtest.Put(n.records, id, recordtest.Row{Launcher: "claude", CompactProfile: compaction.Discussion(), CompactInstructions: "discussion"})
	in := &compactStdin{}
	proc := idleClaude(id, in)
	n.processes.Register(id, "", proc)
	n.idle(t, proc)
	if closes, writes := in.counts(); closes != 1 || writes != 0 || n.processes.Session(id) != nil || proc.IdleCompactable() {
		t.Fatal("did not release the idle process without compacting")
	}
	buf := &compactStdin{}
	proc = idleClaude(id, buf)
	n.processes.Register(id, "", proc)

	n.transcript(t, id, `{"type":"user","sessionId":"`+id+`","message":{"content":"Check guide.md:42?"}}`)

	owns := func(session string) bool { return session == id }
	if leaked := n.pre(t, id, func(string) bool { return false }); leaked != nil || compaction.Load(n.dir, id) != "" {
		t.Fatal("foreign hook accessed discussion")
	}
	out := n.pre(t, id, owns)
	if block, ok := out.(string); !ok || !strings.Contains(block, "guide.md:42") || !strings.Contains(compaction.Load(n.dir, id), "guide.md:42") {
		t.Fatal("missing hook output", out)
	}
	n.idle(t, proc)
	if !strings.Contains(buf.String(), "/compact discussion") {
		t.Fatal(buf.String())
	}
	n.records.ContextCompacted(id, func() string { return "new-checkpoint" })
	st, _ := recordtest.Get(n.records, id)
	evidence := compaction.Restore(compaction.Load(n.dir, id), st.CompactProfile)
	recovery := prompts.RenderCompactRecovery(prompts.CompactRecovery{Language: "en", ID: st.RecoveryPending, Evidence: evidence})
	view, _ := n.records.Get(id)
	block, _, _ := RecoveryBlock(view, "", st.RecoveryPending, recovery)
	const user = "<tag> Correction: check next.md:10"
	msg := block + "\n" + user
	if !strings.Contains(block, "guide.md:42") || transcript.DisplayUserPrompt(proto.Item{Text: msg}) != user || strings.TrimSpace(compat.StripContextBlocks(msg, "", true)) != user {
		t.Fatal(msg)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "sessionId": id, "message": map[string]string{"content": msg}})
	file := n.transcript(t, id, string(line))
	if !compaction.Capture(t.Context(), n.dir, id, file, st.CompactProfile) {
		t.Fatal("second capture failed")
	}
	if got := compaction.Load(n.dir, id); strings.Contains(got, "guide.md:42") || !strings.Contains(got, "next.md:10") {
		t.Fatal(got)
	}

	out = n.pre(t, id, owns)
	merged, ok := out.(string)
	if !ok || strings.Count(merged, "guide.md:42") != 2 || !strings.Contains(merged, "next.md:10") {
		t.Fatal("missing merged discussion", out)
	}
	recordtest.Edit(n.records, id, func(v *recordtest.Row) bool { v.CompactInstructions = ""; return true })
	if out = n.pre(t, id, owns); out == nil {
		t.Fatal("discussion profile without instructions lost hook ledger", out)
	}
	recordtest.Edit(n.records, id, func(v *recordtest.Row) bool {
		v.CompactProfile = compaction.Delivery()
		v.CompactInstructions = "delivery"
		return true
	})
	if out = n.pre(t, id, owns); out != nil {
		t.Fatal("delivery emitted discussion data", out)
	}
}

func TestDiscussionCompactionWithEmptyInstructions(t *testing.T) {
	n := newDiscussionChat(t)
	const id = "11111111-2222-3333-4444-555555555556"

	recordtest.Put(n.records, id, recordtest.Row{Launcher: "claude", CompactProfile: compaction.Discussion(), CompactInstructions: ""})
	n.transcript(t, id, `{"type":"user","sessionId":"`+id+`","message":{"content":"Check guide.md:42?"}}`)
	buf := &compactStdin{}
	proc := idleClaude(id, buf)
	n.processes.Register(id, "", proc)

	t.Run("preCompact", func(t *testing.T) {

		owns := func(session string) bool { return session == id }
		out := n.pre(t, id, owns)
		if block, ok := out.(string); !ok || !strings.Contains(block, "guide.md:42") || !strings.Contains(compaction.Load(n.dir, id), "guide.md:42") {
			t.Fatalf("PreCompact with empty instructions lost discussion ledger: out=%#v", out)
		}
	})

	t.Run("compactIdle", func(t *testing.T) {
		n.idle(t, proc)
		if !strings.Contains(buf.String(), `"content":"/compact"`) {
			t.Fatalf("idle compact with empty instructions did not send bare /compact: %q", buf.String())
		}
	})
}

const emptyCompactionResult = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["Error during compaction: summarization produced empty response"]}`

func TestMainIdleReleaseCompactionReportsEmptySummary(t *testing.T) {
	n, sink := newDiscussionChat(t), &compactStdin{}
	p := idleClaude("11111111-2222-3333-4444-555555555555", sink)
	n.processes.Register(p.ID(), "", p)
	recordtest.Put(n.records, p.ID(), recordtest.Row{Launcher: "claude", IsMain: true, OriginKnown: true, ConfigDir: "default"})
	if !p.LookIdle(time.Now(), ReleaseWindow{}, false, false, true).CompactFirst() {
		t.Fatal("sweep skipped idle compaction")
	}
	previous, _ := recordtest.Get(n.records, p.ID())
	n.idle(t, p)
	st, _ := recordtest.Get(n.records, p.ID())
	if st.Compaction == nil || st.Compaction.State != proto.CompactionRunning || !strings.Contains(sink.String(), `"/compact"`) {
		t.Fatalf("release did not report its compaction: %+v", st.Compaction)
	}
	line := []byte(emptyCompactionResult)
	var ev struct {
		IsError bool `json:"is_error"`
		Errors  json.RawMessage
		Result  string
	}
	if err := json.Unmarshal(line, &ev); err != nil {
		t.Fatal(err)
	}
	done, _ := p.ResultRead(agentexec.TurnResult{Result: ev.Result}, line, nil)
	if !done.Compaction {
		t.Fatal("the failed turn did not end the compaction")
	}
	n.NoBoundary(p.ID(), done, ev.IsError, ev.Result, ev.Errors)
	recordtest.Put(n.records, p.ID(), previous)
	st, _ = recordtest.Get(n.records, p.ID())
	if st.Compaction == nil || st.Compaction.State != proto.CompactionFailed || !strings.Contains(st.Compaction.Error, "summarization produced empty response") {
		t.Fatalf("release lost the provider's reason: %+v", st.Compaction)
	}
	again := p.IdleCompactable()
	if again {
		t.Fatal("the reaper would send /compact again once the process is idle long enough")
	}
}

func TestMainAutomaticCompactionPathsRecordOrigin(t *testing.T) {
	for _, path := range []string{"idle release", "unattended delivery"} {
		t.Run(path, func(t *testing.T) {
			const id = "11111111-2222-3333-4444-555555555556"
			n := newDiscussionChat(t)
			sink := &compactStdin{wrote: make(chan struct{}, 1)}
			p := idleClaude(id, sink)
			n.processes.Register(id, "", p)
			policy := assistantwire.IdleCompaction{Enabled: true, IdleMinutes: 30, ContextTokens: 300000}
			clock := &recordwire.IdleCompactionState{Policy: policy, Since: time.Now().Add(-time.Hour), Tokens: policy.ContextTokens}
			recordtest.Put(n.records, id, recordtest.Row{Launcher: "claude", IsMain: true, OriginKnown: true, IdleCompaction: clock})
			n.transcript(t, id, "")
			var done chan error
			if path == "idle release" {
				n.idle(t, p)
			} else {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				ctx = WithIdleReceipt(ctx, n.records, id, &policy, &proto.MessageSource{Kind: proto.SourcePatrol})
				done = make(chan error, 1)
				go func() { done <- n.BeforeInput(ctx, p, "continue", nil, 0, nil) }()
			}
			select {
			case <-sink.wrote:
			case <-time.After(3 * time.Second):
				t.Fatal("automatic compaction not sent")
			}
			st, _ := recordtest.Get(n.records, id)
			if len(st.AutomaticCompacts) != 1 {
				t.Fatalf("automatic origin records=%d, want 1", len(st.AutomaticCompacts))
			}
			if !p.CompactedTo(90000) {
				t.Fatal("automatic boundary not reported")
			}
			n.EndCompaction(id, "")
			p.ResultRead(agentexec.TurnResult{Succeeded: true}, []byte(`{"type":"result","subtype":"success"}`), nil)
			if done != nil {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
