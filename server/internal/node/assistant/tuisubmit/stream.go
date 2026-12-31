package tuisubmit

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/node/steerrest"
	nativetranscript "github.com/nwverse/persona/server/internal/transcript"
)

type Translator struct {
	pending          atomic.Pointer[firstOutput]
	compact          atomic.Pointer[compactWait]
	busy, apiPending bool            // apiPending: main-thread request waits; start preserves it, explicit local commands clear
	toolPending      map[string]bool // tool_use ids still waiting for their tool_result; the turn is not idle
	awaitingModel    bool            // the main thread's next output is due (last tool returned, or only thinking written so far)
	idleSettled      bool            // Idle() ended the turn without a line that says so; a late row may start it again
	version          string
	messages         map[string]bool // assistant message ids whose message_start went out
	lastText         string          // the turn's last assistant text
	apiError         bool            // that text is an API error notice (isApiErrorMessage)
	apiRequestAt     time.Time       // newest request time; compare event times because file order differs
	undelivered      string          // a message typed during the turn that never reached Claude Code
	interruptAt      steerrest.TranscriptInterrupt
}

type tuiRow struct {
	Type, Subtype, Version string
	QuerySource            string `json:"querySource"`
	Timestamp              string `json:"timestamp"`
	Sidechain              bool   `json:"isSidechain"`
	Meta                   bool   `json:"isMeta"`
	APIError               bool   `json:"isApiErrorMessage"`
	Compact                struct {
		Post int `json:"postTokens"`
	} `json:"compactMetadata"`
	Message struct {
		ID, Model  string
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
		Usage      struct {
			Input       int `json:"input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type tuiBlock struct {
	Type, Text string
	ID         string `json:"id"`
	ToolUseID  string `json:"tool_use_id"`
}

func (r *tuiRow) blocks() []tuiBlock {
	var s string
	if json.Unmarshal(r.Message.Content, &s) == nil {
		return []tuiBlock{{Type: "text", Text: s}}
	}
	var out []tuiBlock
	_ = json.Unmarshal(r.Message.Content, &out)
	return out
}

func NewTranslator() *Translator {
	return &Translator{messages: map[string]bool{}, toolPending: map[string]bool{}}
}

func (t *Translator) Row(line []byte) []map[string]any {
	var r tuiRow
	if json.Unmarshal(line, &r) != nil || r.Sidechain {
		return nil
	}
	if r.Version != "" {
		t.version = r.Version
	}
	switch r.Type {
	case "api-request":
		if r.QuerySource == "repl_main_thread" {
			at, _ := time.Parse(time.RFC3339Nano, r.Timestamp)
			t.apiPending = true
			if at.After(t.apiRequestAt) {
				t.apiRequestAt = at
			}
			if !t.busy && t.idleSettled {
				t.idleSettled = false
				return t.start() // a request after a quiet-window settle: the turn is running again
			}
		}
		return nil
	case "user":
		blocks := r.blocks()
		for _, b := range blocks {
			text := strings.TrimSpace(b.Text)
			if b.Type == "text" && (strings.HasPrefix(text, "<command-name>/compact</command-name>") || isCompactCommandText(text)) {
				if w := t.compact.Load(); w != nil {
					if !w.accepts(r.Timestamp) {
						return nil
					}
					w.command = true
				}
			}
			// A local command starts no model request of its own; discard an earlier turn's stale request.
			if b.Type == "text" && (strings.HasPrefix(text, "<command-name>/") || text == "/compact" || strings.HasPrefix(text, "/compact ")) {
				at, _ := time.Parse(time.RFC3339Nano, r.Timestamp)
				if at.IsZero() || t.apiRequestAt.IsZero() || !t.apiRequestAt.After(at) {
					t.apiPending, t.apiRequestAt, t.awaitingModel = false, time.Time{}, false
				}
			}
			if !r.Meta && b.Type == "text" && strings.HasPrefix(text, "[Request interrupted by user") {
				t.interruptAt.Observe(r.Timestamp) // transcript time, not the node's read time (#33624 R2-Q3)
				return t.end("Request interrupted by user", false, r.Timestamp)
			}
		}
		if r.Meta {
			return nil
		}
		results := 0
		for _, b := range blocks {
			if b.Type != "tool_result" {
				continue
			}
			results++
			if b.ToolUseID == "" {
				if len(t.toolPending) > 0 {
					clear(t.toolPending) // an older transcript without ids: nothing left to wait for
				}
			} else if t.toolPending[b.ToolUseID] {
				delete(t.toolPending, b.ToolUseID)
			}
		}
		if results > 0 {
			if !t.busy {
				if t.idleSettled {
					t.idleSettled = false
					return t.start() // a tool result after a quiet-window settle: the turn is running again
				}
				return nil // a late result of a turn that ended for good (interrupt, turn end) starts nothing
			}
			if len(t.toolPending) == 0 && !t.awaitingModel {
				t.awaitingModel = true // the last tool returned: the main thread's next model call is due
			}
			return nil // within a turn
		}
		// A real new prompt: nothing of the previous turn is still pending, even if its last
		// tool_result never came. Its own row starts (or joins) the turn.
		if len(t.toolPending) > 0 {
			t.toolPending = map[string]bool{}
		}
		if t.awaitingModel {
			t.awaitingModel = false
		}
		t.observePrompt(line, &r)
		return t.start()
	case "attachment":
		t.observePrompt(line, &r)
	case "assistant":
		at, _ := time.Parse(time.RFC3339Nano, r.Timestamp)
		if w := t.compact.Load(); w != nil && !w.command && r.APIError {
			return nil // transient upstream failure while the command retries
		}
		if r.APIError && !r.Meta {
			t.releasePrompt(at)
			t.awaitingModel = false
		}
		if r.Message.Model == "<synthetic>" {
			blocks := r.blocks()
			if len(blocks) == 1 && blocks[0].Type == "text" && nativetranscript.ReplyPlaceholder(blocks[0].Text) {
				t.awaitingModel = false // a whole-reply stand-in: nothing more is due for this turn
				return nil
			}
		}
		out := t.start()
		if !at.Before(t.apiRequestAt) {
			t.apiPending = false
		}
		sawText, sawTool, sawThinking := false, false, false
		if id := r.Message.ID; id != "" && !t.messages[id] {
			t.messages[id] = true
			u := r.Message.Usage
			out = append(out, map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start",
				"message": map[string]any{"model": r.Message.Model, "usage": map[string]any{"input_tokens": u.Input, "cache_read_input_tokens": u.CacheRead, "cache_creation_input_tokens": u.CacheCreate}}}})
		}
		for _, b := range r.blocks() {
			switch b.Type {
			case "tool_use":
				sawTool = true
				if !r.Meta && b.ID != "" {
					t.toolPending[b.ID] = true
				}
			case "text":
				if strings.TrimSpace(b.Text) != "" && !nativetranscript.ReplyPlaceholder(b.Text) {
					sawText = true
				}
			case "thinking", "redacted_thinking":
				sawThinking = true
			}
			if !r.Meta && r.Message.Model != "<synthetic>" && (b.Type == "tool_use" || b.Type == "text" && strings.TrimSpace(b.Text) != "" && !nativetranscript.ReplyPlaceholder(b.Text)) {
				t.releasePrompt(at)
			}
			if b.Type != "text" || b.Text == "" {
				continue
			}
			t.lastText, t.apiError = b.Text, r.APIError
			out = append(out,
				map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": b.Text}}}, map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_stop"}})
		}
		if !r.Meta {
			switch {
			case sawTool:
				if t.awaitingModel {
					t.awaitingModel = false // the tool_use ids are pending until their results
				}
			case sawText:
				// A reply that announced a tool_use has more to write in the same turn.
				if want := r.Message.StopReason == "tool_use"; t.awaitingModel != want {
					t.awaitingModel = want
				}
			case sawThinking:
				if !t.awaitingModel {
					t.awaitingModel = true // only thinking so far: the reply is still being written
				}
			}
		}
		return out
	case "system":
		switch r.Subtype {
		case "compact_boundary":
			if w := t.compact.Load(); w != nil && (!w.accepts(r.Timestamp) || !t.finishCompact(w)) {
				return nil // stale boundaries must not reach the node either
			}
			return []map[string]any{{"type": "system", "subtype": "compact_boundary", "compact_metadata": map[string]any{"post_tokens": r.Compact.Post}}}
		case "turn_duration":
			return t.end(t.lastText, t.apiError, r.Timestamp)
		}
	}
	return nil
}

func (t *Translator) start() []map[string]any {
	if t.busy {
		return nil
	}
	t.busy, t.lastText, t.apiError, t.awaitingModel = true, "", false, false
	init := map[string]any{"type": "system", "subtype": "init"}
	if t.version != "" {
		init["claude_code_version"] = t.version
	}
	return []map[string]any{init}
}

func (t *Translator) end(text string, failed bool, timestamp string) []map[string]any {
	at, _ := time.Parse(time.RFC3339Nano, timestamp)
	t.releasePrompt(at)
	if !t.busy {
		return nil
	}
	if w := t.compact.Load(); w != nil && (!w.command || !w.accepts(timestamp) || !t.finishCompact(w)) {
		return nil
	}
	t.busy, t.apiPending, t.apiRequestAt, t.awaitingModel, t.idleSettled = false, false, time.Time{}, false, false
	t.toolPending = map[string]bool{}
	if t.undelivered != "" {
		text, failed, t.undelivered = t.undelivered, true, ""
	}
	subtype := "success"
	if failed {
		subtype = "error_during_execution"
	}
	return []map[string]any{t.interruptAt.Result(subtype, failed, text)}
}

func (t *Translator) Idle() []map[string]any {
	if t.apiPending || len(t.toolPending) > 0 || t.awaitingModel {
		return nil
	}
	ev := t.end(t.lastText, t.apiError, "")
	if len(ev) > 0 {
		t.idleSettled = true
	}
	return ev
}

func (t *Translator) undeliverable(note string) []map[string]any {
	if t.busy {
		t.undelivered = note
		return nil
	}
	return append(t.start(), t.end(note, true, "")...)
}

// Undelivered is what the node hears about count messages that never reached Claude Code: their turn failed, and why. The
// receipt of one that a Stop cancelled says so already. That fails nothing: it ends the turn the node expects of the
// message, and a turn under way keeps its own outcome.
func (t *Translator) Undelivered(err error, count int) []map[string]any {
	if errors.Is(err, errCompactTimeout) {
		return append(t.start(), t.end(err.Error(), true, "")...)
	}
	if errors.Is(err, ErrInputStopped) {
		if t.busy {
			return nil
		}
		return append(t.start(), t.end("Request interrupted by user", false, "")...)
	}
	note := "Interactive Claude Code did not get your message (" + err.Error() + "). Send it again."
	if errors.Is(err, errCompactRetired) {
		// The watcher is exiting. No later idle event can flush a deferred error.
		return append(t.start(), t.end(note, true, "")...)
	}
	if count > 1 {
		note = fmt.Sprintf("Interactive Claude Code did not get your last %d messages (%v). Send them again.", count, err)
	}
	return t.undeliverable(note)
}

func (t *Translator) Busy() bool { return t.busy }

func (t *Translator) HasUndelivered() bool { return t.undelivered != "" }
