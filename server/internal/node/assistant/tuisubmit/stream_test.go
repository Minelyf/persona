package tuisubmit

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestTUISyntheticPlaceholderDoesNotSettleAnAnswer(t *testing.T) {
	tr := NewTranslator()
	tr.Row([]byte(`{"type":"user","message":{"content":"hello"}}`))
	if ev := tr.Row([]byte(`{"type":"assistant","message":{"id":"s","model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`)); len(ev) != 0 {
		t.Fatalf("a synthetic reply reached the assistant stream: %v", ev)
	}
	events := tr.Row([]byte(`{"type":"system","subtype":"turn_duration"}`))
	if len(events) != 1 || events[0]["result"] != "" {
		t.Fatalf("expected an empty turn for the missing-reply recovery: %v", events)
	}
}

func TestTUITranslatorReadsATranscriptAsStreamJSON(t *testing.T) {
	rows := []string{
		`{"type":"permission-mode"}`, `{"type":"user","version":"2.1.325","message":{"role":"user","content":"<persona-context>x</persona-context>\n\nhi"}}`,
		`{"type":"assistant","version":"2.1.325","message":{"id":"m1","model":"claude-haiku","content":[{"type":"thinking","thinking":""}],"usage":{"input_tokens":2,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}`, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"Hello"}]}}`, `{"type":"assistant","isSidechain":true,"message":{"id":"s1","content":[{"type":"text","text":"sub"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`, `{"type":"system","subtype":"turn_duration","durationMs":10}`, `{"type":"system","subtype":"turn_duration","durationMs":10}`,
		`{"type":"user","message":{"content":"<task-notification>done</task-notification>"}}`, `{"type":"assistant","isApiErrorMessage":true,"message":{"id":"m2","content":[{"type":"text","text":"API Error: 429"}]}}`, `{"type":"system","subtype":"turn_duration"}`,
		`{"type":"user","message":{"content":"again"}}`, `{"type":"system","subtype":"compact_boundary","compactMetadata":{"postTokens":1234}}`, `{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
	}
	tr := NewTranslator()
	var got []string
	for _, r := range rows {
		for _, ev := range tr.Row([]byte(r)) {
			b, _ := json.Marshal(ev)
			got = append(got, string(b))
		}
	}
	want := []string{
		`{"claude_code_version":"2.1.325","subtype":"init","type":"system"}`,
		`{"event":{"message":{"model":"claude-haiku","usage":{"cache_creation_input_tokens":5,"cache_read_input_tokens":100,"input_tokens":2}},"type":"message_start"},"type":"stream_event"}`,
		`{"event":{"delta":{"text":"Hello","type":"text_delta"},"type":"content_block_delta"},"type":"stream_event"}`, `{"event":{"type":"message_stop"},"type":"stream_event"}`,
		`{"is_error":false,"result":"Hello","subtype":"success","type":"result"}`, `{"claude_code_version":"2.1.325","subtype":"init","type":"system"}`,
		`{"event":{"message":{"model":"","usage":{"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"input_tokens":0}},"type":"message_start"},"type":"stream_event"}`,
		`{"event":{"delta":{"text":"API Error: 429","type":"text_delta"},"type":"content_block_delta"},"type":"stream_event"}`, `{"event":{"type":"message_stop"},"type":"stream_event"}`,
		`{"is_error":true,"result":"API Error: 429","subtype":"error_during_execution","type":"result"}`, `{"claude_code_version":"2.1.325","subtype":"init","type":"system"}`,
		`{"compact_metadata":{"post_tokens":1234},"subtype":"compact_boundary","type":"system"}`, `{"is_error":false,"result":"Request interrupted by user","subtype":"success","type":"result"}`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("an idle screen after the turn ended ended it again: %v", ev)
	}
}

func TestTUIIdleWaitsForMainThreadAPIRequest(t *testing.T) {
	tr := NewTranslator()
	feed := func(rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	idle := func(want int) {
		t.Helper()
		if ev := tr.Idle(); len(ev) != want {
			t.Fatalf("idle events %v, want %d", ev, want)
		}
	}
	feed(`{"type":"api-request","timestamp":"2026-12-15T00:00:00Z","querySource":"repl_main_thread"}`,
		`{"type":"user","message":{"content":"hi"}}`)
	idle(0) // the first request can be written before its user row
	feed(`{"type":"api-request","timestamp":"2026-12-15T00:00:02Z","querySource":"repl_main_thread"}`)
	idle(0)
	feed(`{"type":"assistant","timestamp":"2026-12-15T00:00:01Z","message":{"id":"a","content":[{"type":"text","text":"old"}]}}`)
	idle(0) // request B still waits behind request A's older answer
	out := feed(`{"type":"assistant","timestamp":"2026-12-15T00:00:03Z","message":{"id":"b","content":[{"type":"text","text":"answer"}]}}`,
		`{"type":"system","subtype":"turn_duration"}`)
	if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "answer" {
		t.Fatalf("the real answer did not settle: %v", out)
	}
	feed(`{"type":"user","message":{"content":"empty"}}`, `{"type":"api-request","querySource":"repl_main_thread"}`)
	idle(0)
	if out = feed(`{"type":"system","subtype":"turn_duration"}`); out[0]["result"] != "" {
		t.Fatalf("a real empty turn did not settle: %v", out)
	}
	feed(`{"type":"user","message":{"content":"/compact"}}`, `{"type":"api-request","querySource":"sdk"}`)
	idle(1) // local commands still settle, and background requests do not block them
	feed(`{"type":"api-request","querySource":"repl_main_thread"}`, `{"type":"user","message":{"content":"stale"}}`)
	idle(0)
	feed(`{"type":"user","isMeta":true,"message":{"content":"<command-name>/compact</command-name>"}}`,
		`{"type":"user","message":{"content":"/compact"}}`)
	idle(1) // a later local command is not wedged by the previous turn's stale request
	feed(`{"type":"api-request","timestamp":"2026-12-15T00:00:06Z","querySource":"repl_main_thread"}`,
		`{"type":"user","timestamp":"2026-12-15T00:00:05Z","message":{"content":"<command-name>/review</command-name>"}}`)
	idle(0) // the command's own newer request is not stale
}

func TestTUIIdleWaitsForRunningTool(t *testing.T) {
	tr := NewTranslator()
	feed := func(rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	feed(`{"type":"user","message":{"content":"run it"}}`,
		`{"type":"api-request","timestamp":"2026-12-15T00:00:01Z","querySource":"repl_main_thread"}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`)
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("a running tool was settled as idle: %v", ev)
	}
	// The tool result arrives after the quiet window: the turn is still running, not restarted.
	if out := feed(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`); len(out) != 0 {
		t.Fatalf("a tool result inside the turn started a new one: %v", out)
	}
	if !tr.Busy() {
		t.Fatal("the turn ended with a tool result")
	}
	out := feed(`{"type":"assistant","timestamp":"2026-12-15T00:00:03Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"system","subtype":"turn_duration"}`)
	if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "done" {
		t.Fatalf("the answer did not settle: %v", out)
	}
}

func TestTUIIdleWaitsForParallelTools(t *testing.T) {
	tr := NewTranslator()
	feed := func(rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	feed(`{"type":"user","message":{"content":"run both"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}},{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`)
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("two running tools were settled as idle: %v", ev)
	}
	// t1 returns first; t2 is still running, so the turn is not over.
	feed(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("one finished tool settled the turn while its sibling ran: %v", ev)
	}
	if !tr.Busy() {
		t.Fatal("the turn ended after the first of two tool results")
	}
	// Both results in one user row.
	feed(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}}`)
	out := feed(`{"type":"assistant","timestamp":"2026-12-15T00:00:03Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"system","subtype":"turn_duration"}`)
	if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "done" {
		t.Fatalf("the answer did not settle: %v", out)
	}
}

func TestTUIIdleWaitsForToolsWithResultsInOneRow(t *testing.T) {
	tr := NewTranslator()
	feed := func(rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	feed(`{"type":"user","message":{"content":"run both"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}},{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a"},{"type":"tool_result","tool_use_id":"t2","content":"b"}]}}`)
	if !tr.Busy() {
		t.Fatal("the turn ended on a tool result row")
	}
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("the turn settled after one row returned both tools: %v", ev)
	}
	out := feed(`{"type":"assistant","timestamp":"2026-12-15T00:00:03Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"system","subtype":"turn_duration"}`)
	if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "done" {
		t.Fatalf("the answer did not settle: %v", out)
	}
}

func TestTUIIdleWaitsForToolsWithReversedResults(t *testing.T) {
	tr := NewTranslator()
	feed := func(rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	feed(`{"type":"user","message":{"content":"run both"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}},{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"b"}]}}`)
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("t2 returning before t1 settled the turn: %v", ev)
	}
	feed(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a"}]}}`)
	if !tr.Busy() {
		t.Fatal("the turn ended after the last tool result")
	}
	if ev := tr.Idle(); ev != nil {
		t.Fatalf("the turn settled after both tools returned: %v", ev)
	}
}

func TestTUILateRowsDoNotKeepTheSessionBusy(t *testing.T) {
	feed := func(tr *Translator, rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	t.Run("late tool_result after an interrupt", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"run it"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`,
			`{"type":"user","message":{"content":"[Request interrupted by user]"}}`)
		if tr.Busy() {
			t.Fatal("the interrupted turn stayed busy")
		}
		feed(tr, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
		if tr.Busy() {
			t.Fatal("a late tool_result after the interrupt made the session busy again")
		}
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("the interrupted turn settled twice: %v", ev)
		}
	})
	t.Run("orphan api-request after a normal turn end", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"text","text":"done"}]}}`,
			`{"type":"system","subtype":"turn_duration"}`)
		if tr.Busy() {
			t.Fatal("the turn did not end")
		}
		feed(tr, `{"type":"api-request","timestamp":"2026-12-15T00:00:04Z","querySource":"repl_main_thread"}`)
		if tr.Busy() {
			t.Fatal("an orphan api-request after the turn end made the session busy again")
		}
	})
}

func TestTUILateRowsRestartAfterAQuietWindowSettle(t *testing.T) {
	feed := func(tr *Translator, rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	tr := NewTranslator()
	feed(tr, `{"type":"user","message":{"content":"hi"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"text","text":"done"}]}}`)
	if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
		t.Fatalf("the quiet window did not settle: %v", ev)
	}
	out := feed(tr, `{"type":"assistant","timestamp":"2026-12-15T00:00:20Z","message":{"id":"b","content":[{"type":"text","text":"late"}]}}`)
	if len(out) == 0 || out[0]["subtype"] != "init" || !tr.Busy() {
		t.Fatalf("a late assistant row after the quiet-window settle did not restart the turn: %v busy=%v", out, tr.Busy())
	}
}

func TestTUIIdleWaitsWhileWaitingForModel(t *testing.T) {
	feed := func(tr *Translator, rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	t.Run("last tool returned, no request row yet", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"run it"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("the turn settled while the model was due: %v", ev)
		}
		out := feed(tr, `{"type":"assistant","timestamp":"2026-12-15T00:00:20Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
			`{"type":"system","subtype":"turn_duration"}`)
		if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "done" {
			t.Fatalf("the answer did not settle: %v", out)
		}
	})
	t.Run("only redacted thinking written so far", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"think"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"redacted_thinking","data":"opaque"}]}}`)
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("a reply with only redacted thinking settled as idle: %v", ev)
		}
		feed(tr, `{"type":"assistant","timestamp":"2026-12-15T00:00:20Z","message":{"id":"a","content":[{"type":"text","text":"answer"}]}}`)
		if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
			t.Fatalf("text did not clear the waiting state: %v", ev)
		}
	})
	t.Run("only thinking written so far", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"think"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"thinking","thinking":""}]}}`)
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("a thinking-only reply settled as idle: %v", ev)
		}
		feed(tr, `{"type":"assistant","timestamp":"2026-12-15T00:00:20Z","message":{"id":"a","content":[{"type":"text","text":"answer"}]}}`)
		if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
			t.Fatalf("text did not clear the waiting state: %v", ev)
		}
	})
	t.Run("text clears the waiting state", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"text","text":"done"}]}}`)
		if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
			t.Fatalf("a finished text reply did not settle: %v", ev)
		}
	})
	t.Run("API error clears the waiting state", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"thinking","thinking":""}]}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:03Z","isApiErrorMessage":true,"message":{"id":"b","content":[{"type":"text","text":"API Error: 429"}]}}`)
		if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
			t.Fatalf("an API error did not clear the waiting state: %v", ev)
		}
	})
	t.Run("interrupt clears the waiting state", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"thinking","thinking":""}]}}`)
		out := feed(tr, `{"type":"user","message":{"content":"[Request interrupted by user]"}}`)
		if len(out) == 0 || out[0]["type"] != "result" || tr.Busy() {
			t.Fatalf("the interrupt did not end the turn: %v busy=%v", out, tr.Busy())
		}
	})
	t.Run("turn_duration clears the waiting state", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"thinking","thinking":""}]}}`)
		out := feed(tr, `{"type":"system","subtype":"turn_duration"}`)
		if len(out) == 0 || out[0]["type"] != "result" || tr.Busy() {
			t.Fatalf("turn_duration did not end the turn: %v busy=%v", out, tr.Busy())
		}
	})
	t.Run("local command still settles by quiet", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"/compact"}}`)
		if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
			t.Fatalf("a local command did not settle by quiet: %v", ev)
		}
	})
	t.Run("sidechain rows do not count as main-thread output", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"hi"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"thinking","thinking":""}]}}`,
			`{"type":"assistant","isSidechain":true,"timestamp":"2026-12-15T00:00:03Z","message":{"id":"s","content":[{"type":"text","text":"sub"}]}}`,
			`{"type":"assistant","isSidechain":true,"timestamp":"2026-12-15T00:00:03Z","message":{"id":"s2","content":[{"type":"tool_use","id":"st","name":"Bash","input":{}}]}}`)
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("a sidechain row cleared the main-thread waiting state: %v", ev)
		}
	})
}

func TestTUIIdleWaitsAfterTextThatAnnouncedAToolUse(t *testing.T) {
	feed := func(tr *Translator, rows ...string) []map[string]any {
		var out []map[string]any
		for _, s := range rows {
			out = append(out, tr.Row([]byte(s))...)
		}
		return out
	}
	t.Run("stop_reason tool_use keeps the turn busy", func(t *testing.T) {
		tr := NewTranslator()
		feed(tr, `{"type":"user","message":{"content":"go"}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","stop_reason":"tool_use","content":[{"type":"text","text":"Let me check."}]}}`)
		if ev := tr.Idle(); ev != nil {
			t.Fatalf("text announcing a tool_use settled the turn: %v", ev)
		}
		out := feed(tr, `{"type":"assistant","timestamp":"2026-12-15T00:00:20Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
			`{"type":"assistant","timestamp":"2026-12-15T00:00:25Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
			`{"type":"system","subtype":"turn_duration"}`)
		if last := out[len(out)-1]; last["type"] != "result" || last["result"] != "done" {
			t.Fatalf("the answer did not settle: %v", out)
		}
	})
	for _, tc := range []struct {
		name, stop string
	}{
		{"stop_reason end_turn settles", `"stop_reason":"end_turn",`},
		{"empty stop_reason settles", ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTranslator()
			feed(tr, `{"type":"user","message":{"content":"hi"}}`,
				`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a",`+tc.stop+`"content":[{"type":"text","text":"done"}]}}`)
			if ev := tr.Idle(); len(ev) == 0 || ev[0]["type"] != "result" {
				t.Fatalf("a finished reply did not settle: %v", ev)
			}
		})
	}
}

func TestTUINewPromptClearsStaleToolPending(t *testing.T) {
	tr := NewTranslator()
	for _, s := range []string{
		`{"type":"user","message":{"content":"one"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:00:02Z","message":{"id":"a","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`,
		`{"type":"user","timestamp":"2026-12-15T00:10:00Z","message":{"content":"two"}}`,
		`{"type":"assistant","timestamp":"2026-12-15T00:10:05Z","message":{"id":"b","content":[{"type":"text","text":"done"}]}}`,
	} {
		tr.Row([]byte(s))
	}
	if ev := tr.Idle(); ev == nil {
		t.Fatal("a new prompt did not clear the previous turn's pending tool")
	}
}
