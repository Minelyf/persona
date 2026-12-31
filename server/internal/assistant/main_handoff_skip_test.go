//go:build !assistant_shard || assistant_conversation

package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/convtags/grouptest"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/schedule"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func mainHandoffCheck(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

// assistant.main_handoff_skips_background leaves background rounds out; off by default, old nodes return every round.
func TestDirectionHandoffAsksToSkipTheBackgroundRounds(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	var asked []map[string]any
	f.answerNode(DeviceAssistantHandoff, func(_ string, raw json.RawMessage) (any, error) {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		asked = append(asked, p)
		return mainHandoff{Summary: "the plan so far"}, nil
	})
	h, _, err := directionHandoffHost{s}.ReadContext(t.Context(), "server", "conv1")
	mainHandoffCheck(t, err == nil && h == "the plan so far", "default handoff: %q %v", h, err)
	setSettings(t, s, func(v *Settings) { v.MainHandoffSkipsBackground = true })
	h, _, err = directionHandoffHost{s}.ReadContext(t.Context(), "server", "conv1")
	mainHandoffCheck(t, err == nil && h == "the plan so far", "skipping handoff: %q %v", h, err)
	mainHandoffCheck(t, len(asked) == 2, "handoff reads: %+v", asked)
	_, set := asked[0]["skip_background"]
	mainHandoffCheck(t, !set, "off by default, the handoff is asked as before: %+v", asked[0])
	mainHandoffCheck(t, asked[1]["skip_background"] == true && asked[1]["session_id"] == "conv1", "on, the handoff is asked to skip the background rounds: %+v", asked[1])
}

const mainHandoffKey = "assistant.main_handoff"

func leaveMainHandoff(ctx context.Context, s *Service, h mainHandoff) error {
	return s.store().PutSetting(ctx, mainHandoffKey, h)
}

// leftMainHandoff is what is stored for the next main conversation.
func leftMainHandoff(t *testing.T, s *Service) mainHandoff {
	return grouptest.Read[mainHandoff](t, s.store(), mainHandoffKey)
}

// mainchat keeps its own record of a handoff; a segment switch and a direction's replacement read the root's. Both are
// stored and answered by nodes under the same fields: one that only the other has would be dropped on the way through.
func TestMainHandoffRecordsShareTheirFields(t *testing.T) {
	at := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC)
	h := mainHandoff{From: "old", MachineID: "server", Until: at, For: "f", FromEngine: "codex", NativeSessionID: "n", TranscriptPath: "/t",
		FromLauncher: "l", FromModel: "m", Summary: "s", SummarySource: "x", SummaryFallback: "b", OpenTodos: "o", WorkflowProtocols: "w", Partial: true, HistoryMissing: true,
		Older: []prompts.EngineHandoffTranscript{{Engine: "claude", Session: "e", Path: "/e"}},
		Pick:  &models.ModelPick{MachineID: "server", Launcher: "claude", Model: "p", At: at}}
	mustDo(t, json.Unmarshal([]byte(`{"recent":[{"role":"user","text":"hi"}]}`), &h))
	for i, v := 0, reflect.ValueOf(h); i < v.NumField(); i++ {
		mainHandoffCheck(t, !v.Field(i).IsZero(), "fill %s here and in mainchat's record", v.Type().Field(i).Name)
	}
	s := newTestService(t, newFakeHub().withMachine())
	mustDo(t, leaveMainHandoff(t.Context(), s, h))
	sess, err := s.mainConversation().Start(t.Context(), StartParams{Launcher: "claude"}) // empty: the handoff waits in it
	mustDo(t, err)
	h.For, h.Pick = sess.SessionID, nil
	var raw json.RawMessage
	_, err = s.store().Setting(t.Context(), mainHandoffKey, &raw)
	mainHandoffCheck(t, err == nil && string(raw) == string(mustJSON(h)), "stored %s (%v)\nwant   %s", raw, err, mustJSON(h))
}

func TestSupersededMainStartKeepsTheNewerSelection(t *testing.T) {
	ctx, f := t.Context(), newFakeHub().withMachine()
	s := newTestService(t, f)
	idleRotationFixture(t, s, f, time.Now().UTC())
	task, err := s.newTodo(ctx, "Review the draft", "", "conv1", "", true)
	mustDo(t, err)
	_, _, err = s.mainConversation().Renew(ctx, true, "conv1")
	mustDo(t, err)
	before := leftMainHandoff(t, s)
	f.mu.Lock()
	f.beforeAssistantSend = func() { setSettings(t, s, func(v *Settings) { v.Main, v.MainMachineID = "chosen", "server" }) }
	f.mu.Unlock()
	_, err = s.mainConversation().Start(ctx, StartParams{Text: "Continue"})
	mustDo(t, err)
	mainHandoffCheck(t, s.settings(ctx).Main == "chosen", "the start overwrote the selection: %q", s.settings(ctx).Main)
	mainHandoffCheck(t, before.From == "conv1" && reflect.DeepEqual(leftMainHandoff(t, s), before), "the start consumed the handoff: %+v", leftMainHandoff(t, s))
	mainHandoffCheck(t, todoNow(s, task.ID).Origin == "conv1", "the start took the task: %q", todoNow(s, task.ID).Origin)
}

func TestMainStateAcrossRecoveryAndEmptyStart(t *testing.T) {
	ctx, f := t.Context(), newFakeHub().withMachine()
	s := newTestService(t, f)
	now := time.Now().UTC()
	row := idleRotationFixture(t, s, f, now)
	row.Workflows = []proto.Workflow{
		{RunID: "live", Name: "Analyze samples", Phase: "compare", Running: true, Status: proto.WorkflowRunning, StartedAt: now},
		{RunID: "ended", Name: "Finished workflow", Status: proto.WorkflowCompleted, StartedAt: now},
	}
	f.setSessions("server", row)
	sc, err := s.schedule().LockedSchedule(ctx)
	mustDo(t, err)
	sc.Tasks = []schedule.Task{{ID: "reminder", Title: "Check the samples", SessionID: "conv1", MachineID: "server", Repeat: schedule.RepeatOnce, Enabled: true, At: now.Add(time.Hour)}}
	sc.Mu.Unlock()
	putTodo(s, Todo{ID: "concern", Kind: db.KindConcern, Origin: "conv1", Title: "Is the sample complete?", UpdatedAt: now})
	putTodo(s, Todo{ID: "task", Origin: "conv1", Stage: "verify", Title: "Compare samples", UpdatedAt: now})
	choice := proto.AssistantEntry{
		ID: "choice", Type: "decision", Status: "active", By: "user", Text: "Use the smaller set", At: now,
		Scope: proto.AssistantEntryScope{Executor: "assistant"}, Source: proto.AssistantEntrySource{Session: "conv1", Machine: "server"},
	}
	private, other, worker := choice, choice, choice
	private.ID, private.Text, private.Scope.Personal = "private", "excluded", true
	other.ID, other.Text, other.Source.Session = "other", "excluded", "other"
	worker.ID, worker.Text, worker.Scope.Executor = "worker", "excluded", "agent"
	s.memoryEntries = &memEntrySource{entries: []proto.AssistantEntry{choice, private, other, worker}}
	p := ContextParams{SessionID: "conv1", MachineID: "server", RecoveryID: "checkpoint", RecoveryOnly: true}
	data := s.compactRecoverySource(ctx, p)
	for _, want := range []string{"[user decision] Use the smaller set", "[open concern] Is the sample complete?", "[follow-up]", "Check the samples", "[today] verify - Compare samples", "[today] compare - Analyze samples"} {
		if !strings.Contains(data.MainState, want) {
			t.Errorf("missing %q in state %q", want, data.MainState)
		}
	}
	var recovery string
	synctest.Test(t, func(t *testing.T) {
		key := [2]string{p.MachineID, p.SessionID}
		s.compactRecovery.Prepare(t.Context(), key, 0, func(context.Context) compactRecoveryData { return data })
		synctest.Wait()
		if _, ok := s.compactRecovery.Load(key, 0); !ok {
			t.Fatal("checkpoint was not prepared")
		}
		recovery = s.compactRecoveryContext(t.Context(), p).Recovery
	})
	if strings.Contains(data.MainState, "Finished workflow") || strings.Contains(data.MainState, "excluded") {
		t.Fatalf("out-of-scope state: %q", data.MainState)
	}
	_, _, err = s.mainConversation().Renew(ctx, true, "conv1")
	mustDo(t, err)
	sess, err := s.mainConversation().Start(ctx, StartParams{})
	mustDo(t, err)
	first := s.mainConversation().FirstMessage(ctx, sess.SessionID, "", "Continue")
	for name, got := range map[string]string{"recovery": recovery, "first message": first} {
		if data.MainState == "" || strings.Count(got, data.MainState) != 1 || strings.Count(got, "Check the samples") != 1 {
			t.Errorf("%s missing scoped follow-up: %s", name, got)
		}
	}
	if got := s.mainConversation().FirstMessage(ctx, sess.SessionID, "", "Again"); got != "Again" {
		t.Errorf("replayed: %s", got)
	}
}

func TestMainStateIsolationAndConcurrentReads(t *testing.T) {
	ctx, f := t.Context(), newFakeHub().withMachine()
	s := newTestService(t, f)
	now := time.Now().UTC()
	idleRotationFixture(t, s, f, now)
	read := func() string { return (mainChatHost{s}).RollingState(ctx, "server", "conv1") }
	if got := read(); got != "" {
		t.Fatalf("empty state: %q", got)
	}
	for _, todo := range []Todo{
		{ID: "other", Origin: "other", Supervision: &Supervision{Supervisor: "conv1"}},
		{ID: "private", Origin: "conv1", DirectionID: "other"},
		{ID: "thread", Origin: "conv1", Thread: &TodoThread{ThreadID: "work"}},
		{ID: "closed", Origin: "conv1", DoneAt: &now},
		{ID: "cancelled", Origin: "conv1", CancelledAt: &now},
		{ID: "linked", Origin: "conv1", ConversationID: "other"},
		{ID: "space", Origin: "conv1", Spaces: []TodoSpace{{Space: "other"}}},
	} {
		todo.Kind, todo.Title = db.KindConcern, "excluded"
		putTodo(s, todo)
	}
	sc, err := s.schedule().LockedSchedule(ctx)
	mustDo(t, err)
	task := schedule.Task{ID: "active", Title: "Review", MachineID: "server", SessionID: "conv1", Repeat: schedule.RepeatInterval, At: now.Add(time.Hour), Enabled: true, StateNote: &schedule.TaskStateNote{UpdatedAt: now, Text: "Page two"}}
	sc.Tasks = []schedule.Task{task}
	for _, change := range []func(*schedule.Task){
		func(t *schedule.Task) { t.Space = "other" },
		func(t *schedule.Task) { t.SessionID = "other" },
		func(t *schedule.Task) { t.MachineID = "other" },
		func(t *schedule.Task) { t.Visitor = true },
		func(t *schedule.Task) { t.DMVisitor = "visitor" },
		func(t *schedule.Task) { t.TodoID = "private" },
		func(t *schedule.Task) { t.Enabled = false },
		func(t *schedule.Task) { t.Until = now },
	} {
		other := task
		other.ID, other.Title = "outside", "excluded"
		other.StateNote = &schedule.TaskStateNote{UpdatedAt: now, Text: "excluded"}
		change(&other)
		sc.Tasks = append(sc.Tasks, other)
	}
	sc.Mu.Unlock()
	want := read()
	if strings.Contains(want, "excluded") || !strings.Contains(want, "Review") || !strings.Contains(want, "Page two") {
		t.Fatalf("scope: %q", want)
	}
	result := make(chan string, 8)
	for range cap(result) {
		go func() { result <- read() }()
	}
	for range cap(result) {
		if got := <-result; got != want {
			t.Errorf("concurrent read = %q, want %q", got, want)
		}
	}
	mustDo(t, s.guestSet(ctx, "server", "conv1", []string{"example"}))
	if got := read(); got != "" {
		t.Errorf("guest state: %q", got)
	}
}

func TestMainStateDecisionScopeAndImmediateStart(t *testing.T) {
	ctx, f := t.Context(), newFakeHub().withMachine()
	now := time.Now().UTC()
	// A recent choice stays relevant even after its task has closed.
	st := newMemDecisionStore(db.TodoRow{ID: "t", Origin: "conv1", Title: "Compare samples", CreatedAt: now, UpdatedAt: now, DoneAt: &now})
	s := newServiceOn(t, f, st)
	idleRotationFixture(t, s, f, now)
	st.mu.Lock()
	st.decisions["t"] = []db.TodoDecisionRow{
		{ID: "ok", TodoID: "t", Source: db.DecisionManual, Choice: "Check both sets", CreatedAt: now},
		{ID: "agent", TodoID: "t", Source: db.DecisionAgent, Choice: "excluded", CreatedAt: now},
		{ID: "old", TodoID: "t", Source: db.DecisionCard, Choice: "excluded", CreatedAt: now.AddDate(0, 0, -8)},
		{ID: "other", TodoID: "t", Source: db.DecisionCard, SourceSession: "other", Choice: "excluded", CreatedAt: now},
		{ID: "past", TodoID: "t", Source: db.DecisionManual, SupersededBy: "ok", Choice: "excluded", CreatedAt: now},
	}
	st.mu.Unlock()
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) { return mainHandoff{}, nil })
	_, carried, err := s.mainConversation().Renew(ctx, true, "conv1")
	mustDo(t, err)
	if !carried {
		t.Fatal("state alone did not count as a handoff")
	}
	sess, err := s.mainConversation().Start(ctx, StartParams{Text: "Continue"})
	mustDo(t, err)
	text, _ := f.lastSend(t)["text"].(string)
	if strings.Count(text, "Check both sets") != 1 || strings.Contains(text, "excluded") || !strings.HasSuffix(text, "Continue") {
		t.Errorf("initial text: %q", text)
	}
	if got := s.mainConversation().FirstMessage(ctx, sess.SessionID, "", "Again"); got != "Again" {
		t.Errorf("replayed: %q", got)
	}
}
