package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func originResolverFixture(t *testing.T, tasks []Task, runs []ScheduleRun, ledger string) (*Component, *memSettingsCAS) {
	t.Helper()
	store := newMemSettingsCAS()
	if ledger != "" {
		store.docs["assistant.origins"] = []byte(ledger)
	}
	c := New(&ownerRunHost{store: store})
	c.sched.Loaded = true
	c.sched.Tasks = tasks
	c.sched.Runs = runs
	return c, store
}

func taskOriginLedger(ref, by, machine string, visitor bool) string {
	return `{"run-1":{"machine_id":"` + machine + `","origin":"task","ref":"` + ref + `","by":"` + by + `"` +
		`,"visitor":` + boolString(visitor) + `}}`
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func TestTaskOriginForRunVerifiesTaskStartLedger(t *testing.T) {
	ctx := context.Background()
	task := Task{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1",
		OriginMachineID: "home", OriginSessionID: "main"}
	ledger := taskOriginLedger("t1", "start", "srv", false)

	c, _ := originResolverFixture(t, []Task{task}, nil, ledger)
	om, os, ok := c.TaskOriginForRun(ctx, "srv", "run-1")
	if !ok || om != "home" || os != "main" {
		t.Fatalf("got %q/%q ok=%v, want home/main true", om, os, ok)
	}
}

func TestTaskOriginForRunFallbackChain(t *testing.T) {
	ctx := context.Background()
	ledger := taskOriginLedger("t1", "start", "srv", false)

	t.Run("legacy source session", func(t *testing.T) {
		task := Task{ID: "t1", MachineID: "home", SessionID: "main", RunMachineID: "srv", RunSessionID: "run-1"}
		c, _ := originResolverFixture(t, []Task{task}, nil, ledger)
		om, os, ok := c.TaskOriginForRun(ctx, "srv", "run-1")
		if !ok || om != "home" || os != "main" {
			t.Fatalf("got %q/%q ok=%v, want legacy home/main", om, os, ok)
		}
	})

	t.Run("run history origin", func(t *testing.T) {
		task := Task{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1"}
		runs := []ScheduleRun{{RefID: "t1", MachineID: "srv", SessionID: "run-1",
			OriginMachineID: "home", OriginSessionID: "main"}}
		c, _ := originResolverFixture(t, []Task{task}, runs, ledger)
		om, os, ok := c.TaskOriginForRun(ctx, "srv", "run-1")
		if !ok || om != "home" || os != "main" {
			t.Fatalf("got %q/%q ok=%v, want run-history home/main", om, os, ok)
		}
	})

	t.Run("legacy same session is not an origin", func(t *testing.T) {
		task := Task{ID: "t1", MachineID: "srv", SessionID: "run-1", RunMachineID: "srv", RunSessionID: "run-1"}
		c, _ := originResolverFixture(t, []Task{task}, nil, ledger)
		if _, _, ok := c.TaskOriginForRun(ctx, "srv", "run-1"); ok {
			t.Fatal("same session as legacy source was accepted as a distinct creator")
		}
	})
}

func TestTaskOriginForRunFailsClosed(t *testing.T) {
	ctx := context.Background()
	base := Task{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1",
		OriginMachineID: "home", OriginSessionID: "main"}

	cases := []struct {
		name    string
		task    Task
		runs    []ScheduleRun
		ledger  string
		machine string
	}{
		{"missing ledger", base, nil, "", "srv"},
		{"backfill record", base, nil, taskOriginLedger("t1", "backfill", "srv", false), "srv"},
		{"wrong ref", base, nil, taskOriginLedger("other", "start", "srv", false), "srv"},
		{"wrong origin kind", base, nil, `{"run-1":{"machine_id":"srv","origin":"user","ref":"t1","by":"start"}}`, "srv"},
		{"machine mismatch", base, nil, taskOriginLedger("t1", "start", "srv", false), "other"},
		{"visitor run", func() Task { t := base; t.Visitor = true; return t }(), nil, taskOriginLedger("t1", "start", "srv", false), "srv"},
		{"DM visitor task", func() Task { t := base; t.DMVisitor = "dm"; return t }(), nil, taskOriginLedger("t1", "start", "srv", false), "srv"},
		{"visitor ledger", base, nil, taskOriginLedger("t1", "start", "srv", true), "srv"},
		{"partial explicit origin", func() Task { t := base; t.OriginSessionID = ""; return t }(), nil, taskOriginLedger("t1", "start", "srv", false), "srv"},
		{"missing run session", func() Task { t := base; t.RunSessionID = "other"; return t }(), nil, taskOriginLedger("t1", "start", "srv", false), "srv"},
		{"conflicting run origins", Task{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1"},
			[]ScheduleRun{
				{RefID: "t1", MachineID: "srv", SessionID: "run-1", OriginMachineID: "home", OriginSessionID: "main"},
				{RefID: "t1", MachineID: "srv", SessionID: "run-1", OriginMachineID: "home", OriginSessionID: "other"},
			}, taskOriginLedger("t1", "start", "srv", false), "srv"},
		{"extension-opened origin", base, nil, `{"run-1":{"machine_id":"srv","origin":"task","ref":"t1","by":"start","ext":"extension"}}`, "srv"},
		{"empty recorded machine", base, nil, `{"run-1":{"machine_id":"","origin":"task","ref":"t1","by":"start"}}`, "srv"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := originResolverFixture(t, []Task{tc.task}, tc.runs, tc.ledger)
			if _, _, ok := c.TaskOriginForRun(ctx, tc.machine, "run-1"); ok {
				t.Fatal("TaskOriginForRun returned an origin for an invalid/ambiguous claim")
			}
		})
	}
}

func TestTaskOriginForRunRejectsMultipleTaskClaims(t *testing.T) {
	ctx := context.Background()
	tasks := []Task{
		{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1", OriginMachineID: "home", OriginSessionID: "main"},
		{ID: "t2", RunMachineID: "srv", RunSessionID: "run-1", OriginMachineID: "home", OriginSessionID: "other"},
	}
	ledger := taskOriginLedger("t1", "start", "srv", false)
	c, _ := originResolverFixture(t, tasks, nil, ledger)
	if _, _, ok := c.TaskOriginForRun(ctx, "srv", "run-1"); ok {
		t.Fatal("multiple tasks claiming one run session were accepted")
	}
}

func TestTaskOriginForRunReadsRunHistoryWhenScheduleNotLoaded(t *testing.T) {
	ctx := context.Background()
	store := newMemSettingsCAS()
	tasks := []Task{{ID: "t1", RunMachineID: "srv", RunSessionID: "run-1"}}
	runs := []ScheduleRun{{RefID: "t1", MachineID: "srv", SessionID: "run-1",
		OriginMachineID: "home", OriginSessionID: "main"}}
	if err := store.PutSetting(ctx, TasksKey, tasks); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSetting(ctx, RunsKey, runs); err != nil {
		t.Fatal(err)
	}
	store.docs["assistant.origins"] = []byte(taskOriginLedger("t1", "start", "srv", false))
	c := New(&ownerRunHost{store: store})
	om, os, ok := c.TaskOriginForRun(ctx, "srv", "run-1")
	if !ok || om != "home" || os != "main" {
		t.Fatalf("got %q/%q ok=%v, want persisted task/run fallback", om, os, ok)
	}
}

type originCreationHost struct{ Host }

func (originCreationHost) SelfSpace(context.Context, string) (string, bool) { return "", true }
func (originCreationHost) IsInternalScheduleCaller(context.Context, string, string) bool {
	return false
}

func TestToolScheduleRoutineRejectsForeignProtectedEdit(t *testing.T) {
	for _, field := range []struct{ name, raw string }{
		{"title", `"title":"New title"`},
		{"prompt", `"prompt":"new prompt"`},
		{"run_if", `"run_if":{"command":"true"}`},
		{"execution_machine_id", `"execution_machine_id":"remote"`},
		{"todo_id_clear", `"todo_id":""`},
		{"delivery", `"delivery":{}`},
		{"weekdays_empty", `"weekdays":[]`},
	} {
		t.Run(field.name, func(t *testing.T) {
			f := newFakeHubST().withMachine()
			h := newTestServiceSK(t, f)
			original := Task{ID: "rt1", Title: "Routine", Prompt: "old prompt", Repeat: RepeatDaily,
				Time: "09:00", Weekdays: []int{1, 3}, Enabled: true,
				OriginMachineID: "server", OriginSessionID: "conv1",
				ExecutionMachineID: "server", TodoID: "todo-base",
				RunIf:    &RoutineCheck{RoutineCheckParams: proto.RoutineCheckParams{Command: "true"}},
				Delivery: &assistantwire.TaskDelivery{ThreadID: "om_base"}}
			setTasks(h, original)
			_, err := h.ToolScheduleRoutine(context.Background(), "server", "main",
				json.RawMessage(`{"id":"rt1",`+field.raw+`}`))
			if err == nil {
				t.Fatalf("%s edit was accepted", field.name)
			}
			got, ok := taskByID(h, "rt1")
			if !ok || got.Title != original.Title || got.Prompt != original.Prompt ||
				got.ExecutionMachineID != original.ExecutionMachineID || got.TodoID != original.TodoID ||
				got.Weekdays == nil || len(got.Weekdays) != len(original.Weekdays) || got.Weekdays[0] != 1 ||
				got.RunIf == nil || got.RunIf.Command != "true" || got.Delivery == nil ||
				got.Delivery.ThreadID != "om_base" {
				t.Fatalf("%s edit mutated the task: %+v", field.name, got)
			}
		})
	}
}

type denyTodoBook struct {
	testPorts
	todo ScheduledTodo
}

func (d *denyTodoBook) EnsureScheduledTodos(context.Context) error { return nil }
func (d *denyTodoBook) ScheduledTodo(string) (ScheduledTodo, bool) { return d.todo, true }
func (d *denyTodoBook) CanSuperviseScheduledTodo(context.Context, string, string, string) bool {
	return false
}

func TestFollowupOnceUnauthorizedLeavesNoTask(t *testing.T) {
	f := newFakeHubST().withMachine()
	c := newTestServiceSK(t, f)
	c.todoBook = &denyTodoBook{todo: evidenceTodo{sv: evidenceSupervision{}}}
	setTasks(c)
	_, err := c.ToolScheduleFollowup(context.Background(), "server", "unrelated",
		json.RawMessage(`{"prompt":"Advance","at":"30m","todo_id":"todo-1"}`))
	if err == nil || !strings.Contains(err.Error(), "does not supervise") {
		t.Fatalf("err=%v, want supervision rejection", err)
	}
	tasks, _ := scheduleState(c)
	if len(tasks) != 0 {
		t.Fatalf("refused follow-up left tasks: %+v", tasks)
	}
}

type allowTodoBook struct {
	testPorts
	todo ScheduledTodo
}

func (d *allowTodoBook) EnsureScheduledTodos(context.Context) error { return nil }
func (d *allowTodoBook) ScheduledTodo(string) (ScheduledTodo, bool) { return d.todo, true }
func (d *allowTodoBook) CanSuperviseScheduledTodo(context.Context, string, string, string) bool {
	return true
}

func TestFollowupAuthorizedTodoIDPersists(t *testing.T) {
	f := newFakeHubST().withMachine()
	c := newTestServiceSK(t, f)
	c.host = originCreationHost{Host: c.host}
	c.todoBook = &allowTodoBook{todo: evidenceTodo{sv: evidenceSupervision{}}}
	setTasks(c)
	_, err := c.ToolScheduleFollowup(context.Background(), "server", "main",
		json.RawMessage(`{"prompt":"Advance","at":"30m","todo_id":"todo-1"}`))
	if err != nil {
		t.Fatalf("authorized follow-up failed: %v", err)
	}
	tasks, _ := scheduleState(c)
	if len(tasks) != 1 || tasks[0].TodoID != "todo-1" {
		t.Fatalf("todo_id not persisted: %+v", tasks)
	}
}

func TestRoutineProtectedEditMatrix(t *testing.T) {
	sp := func(v string) *string { return &v }
	bp := func(v bool) *bool { return &v }
	fields := []struct {
		name string
		set  func(*routineEditArgs)
	}{
		{"title", func(a *routineEditArgs) { a.Title = "new title" }},
		{"prompt", func(a *routineEditArgs) { a.Prompt = "new prompt" }},
		{"run_if", func(a *routineEditArgs) { a.RunIf = json.RawMessage(`{"command":"true"}`) }},
		{"execution_machine_id", func(a *routineEditArgs) { a.ExecutionMachineID = sp("remote") }},
		{"launcher", func(a *routineEditArgs) { a.Launcher = sp("claude") }},
		{"model", func(a *routineEditArgs) { a.Model = sp("model") }},
		{"effort", func(a *routineEditArgs) { a.Effort = sp("low") }},
		{"tier", func(a *routineEditArgs) { a.Tier = sp("tier") }},
		{"delivery", func(a *routineEditArgs) { a.Delivery = json.RawMessage(`{}`) }},
		{"todo_id", func(a *routineEditArgs) { a.TodoID = sp("todo-1") }},
		{"todo_id_clear", func(a *routineEditArgs) { a.TodoID = sp("") }},
		{"report", func(a *routineEditArgs) { a.Report = bp(true) }},
		{"inbox", func(a *routineEditArgs) { a.Inbox = sp("every") }},
		{"inbox_source", func(a *routineEditArgs) { a.InboxSource = sp("source") }},
		{"inbox_folder", func(a *routineEditArgs) { a.InboxFolder = sp("folder") }},
		{"fresh_each_run", func(a *routineEditArgs) { a.FreshEachRun = bp(true) }},
		{"push", func(a *routineEditArgs) { a.Push = sp("asked") }},
		{"enabled_true", func(a *routineEditArgs) { a.Enabled = bp(true) }},
		{"time", func(a *routineEditArgs) { a.Time = "09:00" }},
		{"weekdays", func(a *routineEditArgs) { a.Weekdays = []int{1} }},
		{"weekdays_empty", func(a *routineEditArgs) { a.Weekdays = []int{} }},
		{"cron", func(a *routineEditArgs) { a.Cron = "0 * * * *" }},
		{"until", func(a *routineEditArgs) { a.Until = json.RawMessage(`"2099-01-01T00:00:00Z"`) }},
		{"page_id", func(a *routineEditArgs) { a.PageID = sp("page") }},
		{"catch_up", func(a *routineEditArgs) { a.CatchUp = new(int) }},
	}
	for _, tc := range fields {
		t.Run(tc.name, func(t *testing.T) {
			var a routineEditArgs
			tc.set(&a)
			if !routineEditRequiresOrigin(a, false) {
				t.Fatalf("%s edit must require origin authorization", tc.name)
			}
		})
	}
	safe := []routineEditArgs{
		{Enabled: bp(false)},
		{Tags: &[]string{"review"}},
		{Enabled: bp(false), Tags: &[]string{"review"}},
	}
	for i, a := range safe {
		if routineEditRequiresOrigin(a, false) {
			t.Fatalf("safe metadata edit %d was rejected", i)
		}
	}
	mixed := routineEditArgs{Enabled: bp(false), Prompt: "changed"}
	if !routineEditRequiresOrigin(mixed, false) {
		t.Fatal("pause plus prompt change must require origin")
	}
}

func TestRoutineCallerOriginMatrix(t *testing.T) {
	task := Task{OriginMachineID: "server", OriginSessionID: "main", MachineID: "server", SessionID: "source", RunMachineID: "server", RunSessionID: "run-1"}
	if !routineCallerMatchesOrigin("server", "main", task, false) {
		t.Fatal("creator origin should match")
	}
	if routineCallerMatchesOrigin("server", "source", task, false) {
		t.Fatal("old SessionID must not override immutable origin")
	}
	if !routineCallerMatchesOrigin("server", "run-1", task, true) {
		t.Fatal("ledger-verified current run should match")
	}
	legacy := Task{MachineID: "server", SessionID: "source"}
	if !routineCallerMatchesOrigin("server", "source", legacy, false) {
		t.Fatal("exact legacy source session should match")
	}
	if routineCallerMatchesOrigin("server", "other", legacy, false) {
		t.Fatal("unrelated legacy session must be rejected")
	}
	empty := Task{}
	if routineCallerMatchesOrigin("server", "main", empty, false) {
		t.Fatal("task without provenance must fail closed")
	}
}

func TestToolScheduleFollowupStampsImmutableCreatorOrigin(t *testing.T) {
	f := newFakeHubST().withMachine()
	h := newTestServiceSK(t, f)
	h.host = originCreationHost{Host: h.host}
	args := json.RawMessage(`{"title":"Check","prompt":"Check status","at":"2099-01-01T00:00:00Z","new_conversation":true}`)
	if _, err := h.ToolScheduleFollowup(context.Background(), "server", "main", args); err != nil {
		t.Fatalf("ToolScheduleFollowup: %v", err)
	}
	tasks, _, _, err := h.PeekSchedule(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var task *Task
	for i := range tasks {
		if tasks[i].OriginSessionID == "main" {
			task = &tasks[i]
			break
		}
	}
	if task == nil {
		t.Fatalf("no task with creator origin main among %d tasks", len(tasks))
	}
	if task.OriginMachineID != "server" {
		t.Fatalf("origin machine = %q, want server", task.OriginMachineID)
	}
	if task.SessionID != "" {
		t.Fatalf("new_conversation must clear the mutable source session, got %q", task.SessionID)
	}
}
