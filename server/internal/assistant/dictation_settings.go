package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/extwire"
)

func dictationModeOf(v Settings) string {
	if v.DictationTranscriptionMode != nil && (*v.DictationTranscriptionMode == "hub" || *v.DictationTranscriptionMode == "device") {
		return *v.DictationTranscriptionMode
	}
	return "auto"
}
func dictationExtensionOf(v Settings) string {
	if v.DictationTranscriptionExtension != nil {
		return *v.DictationTranscriptionExtension
	}
	return ""
}

func (s *Service) readDictationSettings(v *Settings, mode, extension json.RawMessage) string {
	if mode != nil {
		if json.Unmarshal(mode, &v.DictationTranscriptionMode) != nil || v.DictationTranscriptionMode == nil || !slices.Contains([]string{"auto", "hub", "device"}, *v.DictationTranscriptionMode) {
			return "bad_dictation_mode"
		}
	}
	if extension != nil {
		if json.Unmarshal(extension, &v.DictationTranscriptionExtension) != nil || v.DictationTranscriptionExtension == nil {
			return "bad_dictation_extension"
		}
		v.DictationTranscriptionInstall = nil
		ref := *v.DictationTranscriptionExtension
		if ref != "" {
			parts := strings.Split(ref, "/")
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.TrimSpace(ref) != ref || s.trans == nil || !s.trans.IsTranscriptionContribution(ref) {
				return "bad_dictation_extension"
			}
			install := s.trans.TranscriptionInstall(ref)
			v.DictationTranscriptionInstall = &install
		}
	}
	return ""
}

func (s *Service) dictationRefOf(v Settings) (string, bool) {
	ref := dictationExtensionOf(v)
	if ref == "" {
		return s.transcriptionRefOf(v)
	}
	return ref, v.DictationTranscriptionInstall == nil || (s.trans != nil && s.trans.TranscriptionInstall(ref) == *v.DictationTranscriptionInstall)
}
func (s *Service) dictationTarget(ctx context.Context) (string, string, error) {
	v := s.settings(ctx)
	if dictationExtensionOf(v) == "" {
		return s.transcriptionTarget(ctx)
	}
	ref, ok := s.dictationRefOf(v)
	if !ok {
		return ref, "", errNotChosen
	}
	return ref, dictationChoice(v), nil
}
func dictationChoice(v Settings) string {
	ref := dictationExtensionOf(v)
	install := ""
	if v.DictationTranscriptionInstall != nil {
		install = *v.DictationTranscriptionInstall
	}
	return ref + "|" + install
}

type dictationReadiness struct {
	mu      sync.Mutex
	choice  string
	ready   bool
	at      time.Time
	probing bool
	gen     uint64
}

// dictationReadyNow never waits for a contribution. A choice change invalidates an in-flight probe.
func (s *Service) dictationReadyNow(v Settings) bool {
	if dictationExtensionOf(v) == "" {
		return s.transcriptionReadyCached()
	}
	ref, chosen := s.dictationRefOf(v)
	if !chosen {
		return false
	}
	// Both choices must still authorize this installation before sharing the meeting cache.
	meetingRef, meetingChosen := s.transcriptionRefOf(v)
	if ref == meetingRef && meetingChosen {
		return s.transcriptionReadyCached()
	}
	c := &s.dictationReady
	choice := dictationChoice(v)
	c.mu.Lock()
	if c.choice != choice {
		c.choice = choice
		c.ready = false
		c.at = time.Time{}
		c.gen++
		c.probing = false
	}
	if !c.probing && time.Since(c.at) >= transcriptionReadyInterval {
		c.probing = true
		gen := c.gen
		go func() {
			ready := false
			if s.trans != nil {
				ctx, cancel := context.WithTimeout(s.runCtx(), transcriptionInfoTimeout)
				defer cancel()
				info, err := s.trans.TranscriptionInfo(ctx, ref)
				ready = err == nil && info.Protocol == extwire.TranscriptionProtocol && info.Setup == "" && slices.Contains(info.Features, extwire.TranscriptionLive)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.gen == gen {
				c.ready = ready
				c.at = time.Now()
				c.probing = false
			}
		}()
	}
	ready := c.ready
	c.mu.Unlock()
	return ready
}

func (s *Service) dictationReadinessChanged() {
	c := &s.dictationReady
	c.mu.Lock()
	c.gen++
	c.at = time.Time{}
	c.ready = false
	c.probing = false
	c.mu.Unlock()
}
