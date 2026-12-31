package voice

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

// Optional, model-neutral Skydive interfaces. Every provider wire that supports the co-pilot channel implements the
// subset it can negotiate; a wire that does not implement them keeps working for ordinary voice calls unchanged.

// skydiveProvider identifies which realtime provider adapter implements the Skydive interfaces.
type skydiveProvider = skydivecore.Provider

const (
	skydiveProviderRealtime = skydivecore.ProviderRealtime
	skydiveProviderVolc     = skydivecore.ProviderVolc
	skydiveProviderGemini   = skydivecore.ProviderGemini
	skydiveProviderFake     = skydivecore.ProviderFake
)

// skydiveCapabilities is the explicit capability set a wire supports and negotiated.
type skydiveCapabilities struct {
	Provider        skydiveProvider `json:"provider"`
	Video           bool            `json:"video"`
	FunctionCalling bool            `json:"function_calling"`
	ToolResult      bool            `json:"tool_result"`
	Interruption    bool            `json:"interruption"`
	Mode            bool            `json:"mode"`
}

// skydiveRequest is what a call asks to negotiate.
type skydiveRequest struct {
	Video           bool
	FunctionCalling bool
	ToolResult      bool
	Interruption    bool
	Mode            bool
}

// skydiveOptions travels in session so a wire's start frame advertises only the negotiated Skydive capabilities.
// Nil or Enabled=false keeps every start frame byte-for-byte as before.
type skydiveOptions struct {
	Enabled      bool
	Mode         skydivecore.Mode
	Video        bool
	Capabilities skydiveCapabilities
}

// videoFormat is the closed set of screen frame encodings accepted on the video input channel.
type videoFormat = skydivecore.VideoFormat

const (
	videoFormatJPEG = skydivecore.VideoFormatJPEG
	videoFormatPNG  = skydivecore.VideoFormatPNG
)

// screenFrame is one screen frame from the app or the native overlay.
type screenFrame struct {
	Data   []byte
	Width  int
	Height int
	Format videoFormat
	Seq    uint64
}

// videoLimits bounds the screen frame channel.
type videoLimits struct {
	MaxWidth  int
	MaxHeight int
	MaxBytes  int
	MaxFPS    int
	MinFPS    int
	Queue     int
}

// defaultVideoLimits are conservative defaults for a 16:9 desktop screen over a realtime call.
func defaultVideoLimits() videoLimits {
	return videoLimits{MaxWidth: 1920, MaxHeight: 1200, MaxBytes: 512 << 10, MaxFPS: 4, MinFPS: 1, Queue: 3}
}

// videoWireCaps is what a wire can take on the video input channel.
type videoWireCaps struct {
	MaxWidth  int
	MaxHeight int
	MaxBytes  int
	MaxFPS    int
	Formats   []videoFormat
}

// VideoInputWire is implemented by wires that accept adaptive screen frames.
type VideoInputWire interface {
	videoCapabilities() videoWireCaps
	videoFrame(screenFrame) (any, error)
}

// videoSubmitStatus is the closed set of outcomes of videoInput.Submit.
type videoSubmitStatus = skydivecore.VideoSubmitStatus

const (
	videoAccepted      = skydivecore.VideoAccepted
	videoDroppedOldest = skydivecore.VideoDroppedOldest
	videoRefusedSize   = skydivecore.VideoRefusedSize
	videoRefusedFormat = skydivecore.VideoRefusedFormat
	videoRefusedRate   = skydivecore.VideoRefusedRate
)

// videoSubmitResult reports what Submit did with one frame.
type videoSubmitResult struct {
	Status       videoSubmitStatus
	DroppedFrame *screenFrame
	CurrentFPS   int
}

// videoInputStats is the bounded-channel counter snapshot.
type videoInputStats struct {
	Accepted      int
	DroppedOldest int
	RefusedSize   int
	RefusedFormat int
	RefusedRate   int
	CurrentFPS    int
	Queued        int
}

// videoInput is a bounded, drop-oldest screen frame queue with adaptive frame rate and size/rate caps.
type videoInput struct {
	mu          sync.Mutex
	limits      videoLimits
	queue       []screenFrame
	currentFPS  int
	lastAccept  time.Time
	accepted    int
	dropped     int
	refusedSize int
	refusedFmt  int
	refusedRate int
	now         func() time.Time
}

// newvideoInput returns a bounded video input channel.
func newvideoInput(limits videoLimits) *videoInput {
	if limits.MaxWidth <= 0 {
		limits.MaxWidth = 1920
	}
	if limits.MaxHeight <= 0 {
		limits.MaxHeight = 1200
	}
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = 512 << 10
	}
	if limits.MaxFPS <= 0 {
		limits.MaxFPS = 4
	}
	if limits.MinFPS <= 0 || limits.MinFPS > limits.MaxFPS {
		limits.MinFPS = 1
	}
	if limits.Queue <= 0 {
		limits.Queue = 3
	}
	return &videoInput{limits: limits, currentFPS: limits.MaxFPS, now: time.Now}
}

// Limits returns the channel limits.
func (v *videoInput) Limits() videoLimits { return v.limits }

// Submit validates and enqueues a frame. When the queue is full the oldest frame is dropped (drop-oldest) and the
// adaptive rate steps down toward MinFPS; a quiet interval steps it back up toward MaxFPS.
func (v *videoInput) Submit(frame screenFrame) videoSubmitResult {
	return v.submitAt(frame, v.now())
}

func (v *videoInput) submitAt(frame screenFrame, now time.Time) videoSubmitResult {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(frame.Data) == 0 || len(frame.Data) > v.limits.MaxBytes || frame.Width <= 0 || frame.Height <= 0 ||
		frame.Width > v.limits.MaxWidth || frame.Height > v.limits.MaxHeight {
		v.refusedSize++
		return videoSubmitResult{Status: videoRefusedSize, CurrentFPS: v.currentFPS}
	}
	if !frame.Format.Valid() {
		v.refusedFmt++
		return videoSubmitResult{Status: videoRefusedFormat, CurrentFPS: v.currentFPS}
	}
	if v.currentFPS < v.limits.MaxFPS && now.Sub(v.lastAccept) >= time.Second {
		v.currentFPS++
	}
	if !v.lastAccept.IsZero() {
		minGap := time.Second / time.Duration(v.currentFPS)
		if now.Sub(v.lastAccept) < minGap {
			v.refusedRate++
			return videoSubmitResult{Status: videoRefusedRate, CurrentFPS: v.currentFPS}
		}
	}
	var dropped *screenFrame
	status := videoAccepted
	if len(v.queue) >= v.limits.Queue {
		old := v.queue[0]
		v.queue = v.queue[1:]
		dropped = &old
		v.dropped++
		status = videoDroppedOldest
		if v.currentFPS > v.limits.MinFPS {
			v.currentFPS--
		}
	}
	v.queue = append(v.queue, frame)
	v.accepted++
	v.lastAccept = now
	return videoSubmitResult{Status: status, DroppedFrame: dropped, CurrentFPS: v.currentFPS}
}

// Pop removes and returns the oldest queued frame.
func (v *videoInput) Pop() (screenFrame, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.queue) == 0 {
		return screenFrame{}, false
	}
	f := v.queue[0]
	v.queue = v.queue[1:]
	return f, true
}

// Clear drops every queued frame.
func (v *videoInput) Clear() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	n := len(v.queue)
	v.queue = nil
	return n
}

// Stats returns a counter snapshot.
func (v *videoInput) Stats() videoInputStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return videoInputStats{Accepted: v.accepted, DroppedOldest: v.dropped, RefusedSize: v.refusedSize,
		RefusedFormat: v.refusedFmt, RefusedRate: v.refusedRate, CurrentFPS: v.currentFPS, Queued: len(v.queue)}
}

// callID is a provider function-call identifier.
type callID = skydivecore.CallID

// typedFunctionCall is the strongly typed form of evToolCall's call.
type typedFunctionCall struct {
	CallID    callID `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// typedToolResult is the strongly typed result sent back on a function call.
type typedToolResult struct {
	CallID callID `json:"call_id"`
	Name   string `json:"name,omitempty"`
	Output string `json:"output"`
	Final  bool   `json:"final"`
}

// FunctionCallingWire encodes a typed function call item for its provider dialect.
type FunctionCallingWire interface {
	functionCall(typedFunctionCall) (any, error)
}

// ToolResultWire encodes a typed function result for its provider dialect.
type ToolResultWire interface {
	toolResult(typedToolResult) ([]any, error)
}

// interruption is a barge-in, physical HID preemption or emergency stop.
type interruption struct {
	Kind   skydivecore.InterruptKind
	Reason string
	At     time.Time
}

// InterruptionWire encodes the provider's immediate cancellation frames.
type InterruptionWire interface {
	interrupt(interruption) []any
}

// ModeWire encodes the provider's co-pilot / autopilot / emergency-stop mode frame.
type ModeWire interface {
	mode(skydivecore.Mode) (any, error)
}

// skydiveWire is implemented by wires that negotiate Skydive capabilities.
type skydiveWire interface {
	skydiveCapabilities() skydiveCapabilities
}

var errSkydiveUnsupported = errors.New("skydive is not supported by this voice dialect")

// negotiateSkydive intersects a call's request with what the wire supports and fails closed on a missing capability.
func negotiateSkydive(w wire, req skydiveRequest) (skydiveCapabilities, error) {
	sw, ok := w.(skydiveWire)
	if !ok {
		return skydiveCapabilities{}, errSkydiveUnsupported
	}
	caps := sw.skydiveCapabilities()
	switch {
	case req.Video && !caps.Video:
		return caps, fmt.Errorf("skydive video is not supported by %s", caps.Provider)
	case req.FunctionCalling && !caps.FunctionCalling:
		return caps, fmt.Errorf("skydive function calling is not supported by %s", caps.Provider)
	case req.ToolResult && !caps.ToolResult:
		return caps, fmt.Errorf("skydive tool results are not supported by %s", caps.Provider)
	case req.Interruption && !caps.Interruption:
		return caps, fmt.Errorf("skydive interruption is not supported by %s", caps.Provider)
	case req.Mode && !caps.Mode:
		return caps, fmt.Errorf("skydive mode is not supported by %s", caps.Provider)
	}
	return caps, nil
}

func dataURL(format videoFormat, data []byte) string {
	mime := "image/jpeg"
	if format == videoFormatPNG {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// replyFrames answers a call: wires implementing ToolResultWire encode the typed function result, the rest keep the
// existing reply path unchanged.
func replyFrames(w wire, delegation, text string, final bool, id string) []any {
	if delegation != "" && final {
		if tw, ok := w.(ToolResultWire); ok {
			if frames, err := tw.toolResult(typedToolResult{CallID: callID(delegation), Output: text, Final: final}); err == nil && len(frames) > 0 {
				return frames
			}
		}
	}
	return w.reply(delegation, text, final, id)
}

func functionCallFromEvent(e event) *typedFunctionCall {
	if e.kind != evToolCall || e.callID == "" || e.name == "" {
		return nil
	}
	return &typedFunctionCall{CallID: callID(e.callID), Name: e.name, Arguments: e.args}
}

func decodeJSONFrame(raw []byte) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}
