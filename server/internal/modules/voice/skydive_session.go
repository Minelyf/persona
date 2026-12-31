package voice

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/nwverse/persona/server/internal/proto"
	skydivecore "github.com/nwverse/persona/server/internal/skydive"
	skydivectl "github.com/nwverse/persona/server/internal/skydive/controller"
)

// skydiveCall is one voice call's Skydive co-pilot state: the mode state machine, the bounded video input channel and
// the interruption wiring. It is nil for every call that did not opt in.
type skydiveCall struct {
	mu          sync.Mutex
	ctrl        *skydivectl.Controller
	video       *videoInput
	caps        skydiveCapabilities
	videoWanted bool
	onInterrupt func(skydivecore.InterruptKind)
}

func newSkydiveCall(caps skydiveCapabilities, videoWanted bool, mode skydivecore.Mode, leaseEpoch, approvalRevision int64, limits videoLimits, onInterrupt func(skydivecore.InterruptKind)) *skydiveCall {
	s := &skydiveCall{ctrl: skydivectl.New(), caps: caps, videoWanted: videoWanted && caps.Video, onInterrupt: onInterrupt}
	if s.videoWanted {
		s.video = newvideoInput(limits)
	}
	if leaseEpoch > 0 && approvalRevision > 0 {
		_ = s.ctrl.GrantLease(leaseEpoch, approvalRevision)
	}
	if mode.Valid() && mode != skydivecore.ModeEmergencyStop {
		_, _ = s.ctrl.SetMode(mode)
	}
	s.ctrl.SetInterruptHook(func(kind skydivecore.InterruptKind) {
		if s.onInterrupt != nil {
			s.onInterrupt(kind)
		}
	})
	return s
}

func (s *skydiveCall) snapshot() skydivecore.State { return s.ctrl.Snapshot() }

func (s *skydiveCall) updateCaps(caps skydiveCapabilities) {
	s.mu.Lock()
	if caps.Provider != "" {
		s.caps = caps
	}
	s.mu.Unlock()
}

func (s *skydiveCall) capabilities() skydiveCapabilities { return s.caps }

func (s *skydiveCall) options() *skydiveOptions {
	st := s.ctrl.Snapshot()
	return &skydiveOptions{Enabled: true, Mode: st.Mode, Video: s.videoWanted, Capabilities: s.caps}
}

func (s *skydiveCall) submitVideo(frame screenFrame) (videoSubmitResult, bool) {
	if s.video == nil {
		return videoSubmitResult{Status: videoRefusedFormat}, false
	}
	return s.video.Submit(frame), true
}

func (s *skydiveCall) popVideo() (screenFrame, bool) {
	if s.video == nil {
		return screenFrame{}, false
	}
	return s.video.Pop()
}

func (s *skydiveCall) videoStats() videoInputStats {
	if s.video == nil {
		return videoInputStats{}
	}
	return s.video.Stats()
}

func (s *skydiveCall) clearVideo() int {
	if s.video == nil {
		return 0
	}
	return s.video.Clear()
}

func (s *skydiveCall) setMode(mode skydivecore.Mode, leaseEpoch, approvalRevision int64) (skydivecore.Report, error) {
	if mode == skydivecore.ModeEmergencyStop {
		return s.ctrl.EmergencyStop("mode set to emergency_stop"), nil
	}
	if mode == skydivecore.ModeAutopilot && leaseEpoch > 0 && approvalRevision > 0 {
		st := s.ctrl.Snapshot()
		if st.LeaseEpoch != leaseEpoch || st.ApprovalRevision != approvalRevision || st.Revoked {
			if err := s.ctrl.GrantLease(leaseEpoch, approvalRevision); err != nil {
				return skydivecore.Report{State: s.ctrl.Snapshot()}, err
			}
		}
	}
	return s.ctrl.SetMode(mode)
}

func (s *skydiveCall) emergencyStop(reason string) skydivecore.Report {
	s.clearVideo()
	return s.ctrl.EmergencyStop(reason)
}

func (s *skydiveCall) humanPreempted(epoch int64) skydivecore.Report {
	s.clearVideo()
	return s.ctrl.HumanPreempted(epoch)
}

func (s *skydiveCall) authorizeBatch(leaseEpoch, approvalRevision int64) error {
	return s.ctrl.AuthorizeBatch(leaseEpoch, approvalRevision)
}

func (s *skydiveCall) registerInFlight(cancel func()) func() {
	return s.ctrl.RegisterInFlight(cancel)
}

func (s *skydiveCall) stop() {
	s.clearVideo()
	s.ctrl.EmergencyStop("call ended")
}

// skydiveVideoFrame decodes the app's base64 screen frame into a screenFrame.
func skydiveVideoFrame(frame, format string, width, height int, seq uint64) (screenFrame, error) {
	data, err := decodeBase64Frame(frame)
	if err != nil {
		return screenFrame{}, err
	}
	f := videoFormat(format)
	if f == "" {
		f = videoFormatJPEG
	}
	return screenFrame{Data: data, Width: width, Height: height, Format: f, Seq: seq}, nil
}

func decodeBase64Frame(s string) ([]byte, error) {
	if s == "" {
		return nil, fmt.Errorf("empty frame")
	}
	return base64.StdEncoding.DecodeString(s)
}

// skydiveBatchRequest is the typed request the voice extension sends to the hub's ControlBatch gate. It carries the
// ControlBatch's approval_revision, lease_epoch and tree_revision untouched and never carries secrets.
type skydiveBatchRequest struct {
	Session      string             `json:"session"`
	Conversation string             `json:"conversation,omitempty"`
	App          string             `json:"app,omitempty"`
	Batch        proto.ControlBatch `json:"batch"`
}

type skydiveBatchResponse struct {
	Receipt json.RawMessage   `json:"receipt"`
	State   skydivecore.State `json:"state"`
}

type skydiveModeRequest struct {
	Machine          string           `json:"machine"`
	Mode             skydivecore.Mode `json:"mode"`
	LeaseEpoch       int64            `json:"lease_epoch,omitempty"`
	ApprovalRevision int64            `json:"approval_revision,omitempty"`
	Reason           string           `json:"reason,omitempty"`
}

type skydiveModeResponse struct {
	Report    skydivecore.Report `json:"report"`
	Available bool               `json:"available"`
}

type skydiveEmergencyRequest struct {
	Machine string `json:"machine"`
	Reason  string `json:"reason,omitempty"`
}

type skydiveStateResponse struct {
	State     skydivecore.State `json:"state"`
	Available bool              `json:"available"`
}

// skydiveControlArgs is skydive_control's tool arguments.
type skydiveControlArgs struct {
	Machine      string             `json:"machine_id"`
	MachineAlt   string             `json:"machine"`
	Session      string             `json:"session_id"`
	Conversation string             `json:"conversation"`
	App          string             `json:"app"`
	Batch        proto.ControlBatch `json:"batch"`
}

// skydiveModeArgs is skydive_mode's tool arguments.
type skydiveModeArgs struct {
	Machine          string           `json:"machine_id"`
	MachineAlt       string           `json:"machine"`
	Mode             skydivecore.Mode `json:"mode"`
	LeaseEpoch       int64            `json:"lease_epoch"`
	ApprovalRevision int64            `json:"approval_revision"`
	Reason           string           `json:"reason"`
}

func (a skydiveControlArgs) machine() string {
	if a.Machine != "" {
		return a.Machine
	}
	return a.MachineAlt
}

func (a skydiveModeArgs) machine() string {
	if a.Machine != "" {
		return a.Machine
	}
	return a.MachineAlt
}
