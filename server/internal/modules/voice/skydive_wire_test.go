package voice

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

func TestSkydiveProviderOrderAndCapabilities(t *testing.T) {
	providers := []struct {
		w    wire
		want skydiveProvider
	}{
		{realtimeWire{}, skydiveProviderRealtime},
		{&volcWire{}, skydiveProviderVolc},
		{geminiLiveWire{}, skydiveProviderGemini},
		{fakeWire{}, skydiveProviderFake},
	}
	for _, tc := range providers {
		sw, ok := tc.w.(skydiveWire)
		if !ok {
			t.Fatalf("%T does not implement skydiveWire", tc.w)
		}
		caps := sw.skydiveCapabilities()
		if caps.Provider != tc.want {
			t.Fatalf("%T provider = %q, want %q", tc.w, caps.Provider, tc.want)
		}
		if !caps.Video || !caps.FunctionCalling || !caps.ToolResult || !caps.Interruption || !caps.Mode {
			t.Fatalf("%T capabilities incomplete: %+v", tc.w, caps)
		}
		got, err := negotiateSkydive(tc.w, skydiveRequest{Video: true, FunctionCalling: true, ToolResult: true, Interruption: true, Mode: true})
		if err != nil || got.Provider != tc.want {
			t.Fatalf("negotiate %T = %+v, %v", tc.w, got, err)
		}
	}
	if _, err := negotiateSkydive(liveWire{}, skydiveRequest{Video: true}); err == nil {
		t.Fatal("liveWire without Skydive support must fail negotiation")
	}
}

func TestRealtimeGASkydiveWireCodec(t *testing.T) {
	w := realtimeWire{}
	// Ordinary start is unchanged without Skydive.
	plain, _ := json.Marshal(w.start(session{Model: "gpt-realtime", Voice: "alloy", InputRate: 24000}))
	if strings.Contains(string(plain), "skydive") {
		t.Fatalf("plain realtime start mentions skydive: %s", plain)
	}
	enabled, _ := json.Marshal(w.start(session{Model: "gpt-realtime", Voice: "alloy", InputRate: 24000,
		Skydive: &skydiveOptions{Enabled: true, Mode: skydivecore.ModeCopilot, Video: true}}))
	if !strings.Contains(string(enabled), `"skydive"`) || !strings.Contains(string(enabled), `"mode":"copilot"`) {
		t.Fatalf("realtime start missing skydive options: %s", enabled)
	}

	frame, err := w.videoFrame(screenFrame{Data: []byte{1, 2, 3}, Width: 640, Height: 480, Format: videoFormatJPEG, Seq: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(frame)
	if !strings.Contains(string(raw), `"input_image"`) || !strings.Contains(string(raw), `data:image/jpeg;base64,AQID`) {
		t.Fatalf("realtime video frame = %s", raw)
	}
	if _, err := w.videoFrame(screenFrame{Format: videoFormatJPEG}); err == nil {
		t.Fatal("empty video frame must fail")
	}

	callFrame, err := w.functionCall(typedFunctionCall{CallID: "call-1", Name: "skydive_control", Arguments: `{"a":1}`})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(callFrame)
	if !strings.Contains(string(raw), `"type":"function_call"`) || !strings.Contains(string(raw), `"call_id":"call-1"`) {
		t.Fatalf("realtime function call frame = %s", raw)
	}

	results, err := w.toolResult(typedToolResult{CallID: "call-1", Output: `{"ok":true}`, Final: true})
	if err != nil || len(results) != 2 {
		t.Fatalf("toolResult = %v, %v", results, err)
	}
	raw, _ = json.Marshal(results[0])
	if !strings.Contains(string(raw), `"type":"function_call_output"`) || !strings.Contains(string(raw), `"call_id":"call-1"`) {
		t.Fatalf("realtime tool result = %s", raw)
	}

	barge := w.interrupt(interruption{Kind: skydivecore.InterruptBargeIn})
	if len(barge) != 2 {
		t.Fatalf("barge-in frames = %v", barge)
	}
	preempt := w.interrupt(interruption{Kind: skydivecore.InterruptHumanPreempt})
	if len(preempt) != 3 {
		t.Fatalf("human preempt frames = %v", preempt)
	}
	raw, _ = json.Marshal(preempt[2])
	if !strings.Contains(string(raw), "skydive_human_preempted") {
		t.Fatalf("human preempt system frame = %s", raw)
	}

	modeFrame, err := w.mode(skydivecore.ModeEmergencyStop)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(modeFrame)
	if !strings.Contains(string(raw), `"skydive_mode":"emergency_stop"`) {
		t.Fatalf("mode frame = %s", raw)
	}
	if _, err := w.mode(skydivecore.Mode("bogus")); err == nil {
		t.Fatal("invalid mode must fail")
	}

	evs := w.decode([]byte(`{"type":"response.function_call_arguments.done","call_id":"call-9","name":"skydive_mode","arguments":"{\"mode\":\"copilot\"}"}`))
	if len(evs) != 2 || evs[1].kind != evToolCall || evs[1].call == nil || evs[1].call.CallID != "call-9" || evs[1].call.Name != "skydive_mode" {
		t.Fatalf("realtime typed function call decode = %+v", evs)
	}
	evs = w.decode([]byte(`{"type":"response.cancelled","response_id":"r1"}`))
	if len(evs) != 1 || evs[0].kind != evInterrupted || evs[0].id != "r1" {
		t.Fatalf("realtime cancelled decode = %+v", evs)
	}
}

func TestVolcSkydiveExplicitNegotiationPreservesAudio(t *testing.T) {
	w := &volcWire{}
	plain, _ := json.Marshal(w.start(session{Model: volcModel, Voice: volcDefaultVoice, Instructions: "hi"}))
	if strings.Contains(string(plain), "skydive") || strings.Contains(string(plain), "capabilities") {
		t.Fatalf("plain volc start unexpectedly negotiated skydive: %s", plain)
	}
	var plainMap map[string]any
	_ = json.Unmarshal(plain, &plainMap)
	sess := plainMap["session"].(map[string]any)
	audio := sess["audio"].(map[string]any)
	in := audio["input"].(map[string]any)
	if in["format"].(map[string]any)["rate"].(float64) != 16000 {
		t.Fatalf("plain volc audio input changed: %v", in)
	}

	enabled, _ := json.Marshal(w.start(session{Model: volcModel, Voice: volcDefaultVoice,
		Skydive: &skydiveOptions{Enabled: true, Mode: skydivecore.ModeCopilot, Video: true}}))
	if !strings.Contains(string(enabled), `"capabilities"`) || !strings.Contains(string(enabled), `"skydive"`) {
		t.Fatalf("volc start missing explicit capability negotiation: %s", enabled)
	}
	evs := w.decode([]byte(`{"type":"session.created","skydive":{"video":true,"function_calling":true,"tool_result":true,"interruption":true,"mode":true}}`))
	if len(evs) != 1 || evs[0].kind != evStarted || evs[0].skydive == nil || evs[0].skydive.Provider != skydiveProviderVolc || !evs[0].skydive.Video {
		t.Fatalf("volc granted capabilities decode = %+v", evs)
	}
	// Existing audio decode still works unchanged.
	evs = w.decode([]byte(`{"type":"response.output_audio.delta","delta":"AQID"}`))
	if len(evs) != 1 || evs[0].kind != evAudio || len(evs[0].audio) != 3 {
		t.Fatalf("volc audio decode changed: %+v", evs)
	}
	frame, err := w.videoFrame(screenFrame{Data: []byte{1}, Width: 10, Height: 10, Format: videoFormatJPEG})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(frame)
	if !strings.Contains(string(raw), `"input_image"`) {
		t.Fatalf("volc video frame = %s", raw)
	}
	results, err := w.toolResult(typedToolResult{CallID: "c1", Output: "done", Final: true})
	if err != nil || len(results) != 1 {
		t.Fatalf("volc tool result = %v, %v", results, err)
	}
	raw, _ = json.Marshal(results[0])
	if !strings.Contains(string(raw), `"role":"tool"`) || !strings.Contains(string(raw), `"call_id":"c1"`) {
		t.Fatalf("volc tool result frame = %s", raw)
	}
	if frames := w.interrupt(interruption{Kind: skydivecore.InterruptHumanPreempt}); len(frames) != 3 {
		t.Fatalf("volc human preempt frames = %v", frames)
	}
	if _, err := w.mode(skydivecore.ModeAutopilot); err != nil {
		t.Fatal(err)
	}
}

func TestGeminiLiveAdapterHooks(t *testing.T) {
	w := geminiLiveWire{}
	caps, err := negotiateSkydive(w, skydiveRequest{Video: true, FunctionCalling: true, ToolResult: true, Interruption: true, Mode: true})
	if err != nil || caps.Provider != skydiveProviderGemini {
		t.Fatalf("gemini capabilities = %+v, %v", caps, err)
	}
	start, _ := json.Marshal(w.start(session{Model: "gemini-live", Instructions: "hi",
		Skydive: &skydiveOptions{Enabled: true, Mode: skydivecore.ModeCopilot, Video: true}}))
	if !strings.Contains(string(start), `"setup"`) || !strings.Contains(string(start), `"skydive"`) {
		t.Fatalf("gemini start = %s", start)
	}
	frame, err := w.videoFrame(screenFrame{Data: []byte{1, 2}, Width: 10, Height: 10, Format: videoFormatJPEG})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(frame)
	if !strings.Contains(string(raw), `"realtimeInput"`) || !strings.Contains(string(raw), `"mediaChunks"`) {
		t.Fatalf("gemini video frame = %s", raw)
	}
	results, err := w.toolResult(typedToolResult{CallID: "c1", Output: "ok", Final: true})
	if err != nil || len(results) != 1 {
		t.Fatalf("gemini tool result = %v, %v", results, err)
	}
	raw, _ = json.Marshal(results[0])
	if !strings.Contains(string(raw), `"toolResponse"`) || !strings.Contains(string(raw), `"c1"`) {
		t.Fatalf("gemini tool result = %s", raw)
	}
	frames := w.interrupt(interruption{Kind: skydivecore.InterruptHumanPreempt})
	if len(frames) != 2 {
		t.Fatalf("gemini human preempt frames = %v", frames)
	}
	raw, _ = json.Marshal(frames[0])
	if !strings.Contains(string(raw), `"audioStreamEnd":true`) {
		t.Fatalf("gemini interruption = %s", raw)
	}
	modeFrame, err := w.mode(skydivecore.ModeEmergencyStop)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(modeFrame)
	if !strings.Contains(string(raw), `"skydive_mode":"emergency_stop"`) {
		t.Fatalf("gemini mode = %s", raw)
	}
	evs := w.decode([]byte(`{"setupComplete":{}}`))
	if len(evs) != 1 || evs[0].kind != evStarted {
		t.Fatalf("gemini setup decode = %+v", evs)
	}
	evs = w.decode([]byte(`{"toolCall":{"functionCalls":[{"id":"c2","name":"skydive_mode","args":{"mode":"copilot"}}]}}`))
	if len(evs) != 2 || evs[1].kind != evToolCall || evs[1].call == nil || evs[1].call.CallID != "c2" {
		t.Fatalf("gemini tool call decode = %+v", evs)
	}
	evs = w.decode([]byte(`{"serverContent":{"interrupted":true,"turnComplete":true}}`))
	if len(evs) != 2 || evs[0].kind != evInterrupted || evs[1].kind != evTurnEnd {
		t.Fatalf("gemini interrupted decode = %+v", evs)
	}
}

func TestFakeWireSkydiveFrames(t *testing.T) {
	w := fakeWire{}
	if frame, err := w.videoFrame(screenFrame{Data: []byte{1, 2, 3}, Width: 10, Height: 10, Format: videoFormatJPEG, Seq: 4}); err != nil {
		t.Fatal(err)
	} else if raw, _ := json.Marshal(frame); !strings.Contains(string(raw), `"type":"fake.video"`) || !strings.Contains(string(raw), `"seq":4`) {
		t.Fatalf("fake video frame = %s", raw)
	}
	if frames, err := w.toolResult(typedToolResult{CallID: "c1", Output: "ok", Final: true}); err != nil || len(frames) != 1 {
		t.Fatalf("fake tool result = %v, %v", frames, err)
	} else if raw, _ := json.Marshal(frames[0]); !strings.Contains(string(raw), `"type":"fake.tool_result"`) {
		t.Fatalf("fake tool result frame = %s", raw)
	}
	if frames := w.interrupt(interruption{Kind: skydivecore.InterruptHumanPreempt}); len(frames) != 1 {
		t.Fatalf("fake interruption = %v", frames)
	} else if raw, _ := json.Marshal(frames[0]); !strings.Contains(string(raw), `"kind":"human_preempted"`) {
		t.Fatalf("fake interruption frame = %s", raw)
	}
	if m, err := w.mode(skydivecore.ModeCopilot); err != nil {
		t.Fatal(err)
	} else if raw, _ := json.Marshal(m); !strings.Contains(string(raw), `"mode":"copilot"`) {
		t.Fatalf("fake mode frame = %s", raw)
	}
	evs := w.decode([]byte(`{"type":"fake.interrupted"}`))
	if len(evs) != 1 || evs[0].kind != evInterrupted {
		t.Fatalf("fake interrupted decode = %+v", evs)
	}
	evs = w.decode([]byte(`{"type":"fake.tool_call","id":"c3","name":"skydive_mode","arguments":"{}"}`))
	if len(evs) != 2 || evs[1].kind != evToolCall || evs[1].call == nil || evs[1].call.Name != "skydive_mode" {
		t.Fatalf("fake tool call decode = %+v", evs)
	}
}

func TestSkydiveTypedCallJSONRoundTrip(t *testing.T) {
	call := typedFunctionCall{CallID: "call-1", Name: "skydive_control", Arguments: `{"mode":"copilot"}`}
	raw, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"call_id":"call-1"`) {
		t.Fatalf("function call json missing call_id: %s", raw)
	}
	var decoded typedFunctionCall
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != call {
		t.Fatalf("function call round trip = %+v, want %+v", decoded, call)
	}

	result := typedToolResult{CallID: "call-1", Name: "skydive_control", Output: `{"ok":true}`, Final: true}
	raw, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"call_id":"call-1"`) {
		t.Fatalf("tool result json missing call_id: %s", raw)
	}
	var decodedResult typedToolResult
	if err := json.Unmarshal(raw, &decodedResult); err != nil {
		t.Fatal(err)
	}
	if decodedResult != result {
		t.Fatalf("tool result round trip = %+v, want %+v", decodedResult, result)
	}
}

func TestVideoInputDropOldestLimitsAndAdaptiveRate(t *testing.T) {
	v := newvideoInput(videoLimits{MaxWidth: 100, MaxHeight: 100, MaxBytes: 16, MaxFPS: 4, MinFPS: 1, Queue: 3})
	base := time.Unix(1000, 0)
	frame := func(seq uint64) screenFrame {
		return screenFrame{Data: []byte{byte(seq)}, Width: 10, Height: 10, Format: videoFormatJPEG, Seq: seq}
	}
	// Size, dimension and format caps refuse without touching the queue.
	if r := v.submitAt(screenFrame{Data: make([]byte, 17), Width: 10, Height: 10, Format: videoFormatJPEG}, base); r.Status != videoRefusedSize {
		t.Fatalf("oversize = %+v", r)
	}
	if r := v.submitAt(screenFrame{Data: []byte{1}, Width: 101, Height: 10, Format: videoFormatJPEG}, base); r.Status != videoRefusedSize {
		t.Fatalf("over-width = %+v", r)
	}
	if r := v.submitAt(screenFrame{Data: []byte{1}, Width: 10, Height: 10, Format: videoFormat("gif")}, base); r.Status != videoRefusedFormat {
		t.Fatalf("bad format = %+v", r)
	}
	// Rate cap refuses two frames inside one interval.
	if r := v.submitAt(frame(1), base); r.Status != videoAccepted {
		t.Fatalf("first = %+v", r)
	}
	if r := v.submitAt(frame(2), base.Add(10*time.Millisecond)); r.Status != videoRefusedRate {
		t.Fatalf("rate cap = %+v", r)
	}
	// Fill the queue with 250 ms gaps (4 fps), then the fourth drops the oldest and lowers the adaptive rate.
	now := base.Add(250 * time.Millisecond)
	for seq := uint64(2); seq <= 3; seq++ {
		if r := v.submitAt(frame(seq), now); r.Status != videoAccepted {
			t.Fatalf("fill %d = %+v", seq, r)
		}
		now = now.Add(250 * time.Millisecond)
	}
	r := v.submitAt(frame(4), now)
	if r.Status != videoDroppedOldest || r.DroppedFrame == nil || r.DroppedFrame.Seq != 1 {
		t.Fatalf("drop-oldest = %+v", r)
	}
	if r.CurrentFPS != 3 {
		t.Fatalf("adaptive fps after drop = %d, want 3", r.CurrentFPS)
	}
	stats := v.Stats()
	if stats.Accepted != 4 || stats.DroppedOldest != 1 || stats.RefusedSize != 2 || stats.RefusedFormat != 1 || stats.RefusedRate != 1 || stats.Queued != 3 {
		t.Fatalf("stats = %+v", stats)
	}
	// Drain the queue, then a quiet second steps the adaptive rate back up.
	if n := v.Clear(); n != 3 {
		t.Fatalf("clear = %d, want 3 queued frames", n)
	}
	r = v.submitAt(frame(5), now.Add(time.Second))
	if r.Status != videoAccepted || r.CurrentFPS != 4 {
		t.Fatalf("adaptive recovery = %+v", r)
	}
	v.Clear()
	if _, ok := v.Pop(); ok {
		t.Fatal("pop after clear returned a frame")
	}
}
