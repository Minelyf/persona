package voice

import (
	"time"

	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

// handleSkydiveInterrupt cuts the model's turn and tells the upstream wire (barge-in, human_preempted or emergency
// stop) and the app's mode indicator. Control cancellations already ran synchronously in the state machine.
func (c *conversation) handleSkydiveInterrupt(kind skydivecore.InterruptKind) {
	sk := c.skydiveCall()
	if sk == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	now := time.Now()
	c.cancelMeetingHoldingLocked()
	c.dropAudio, c.lastAudio, c.cutAt = true, now, time.Time{}
	c.pace.drop(now)
	c.barge = barge{}
	if c.tts != nil {
		c.ttsCutLocked(now, false)
	}
	c.closeAsst()
	c.clearApp()
	c.closeReply(true)
	w, gen := c.w, c.gen
	c.mu.Unlock()
	if iw, ok := w.(InterruptionWire); ok {
		frames := iw.interrupt(interruption{Kind: kind, Reason: string(kind), At: now})
		if len(frames) > 0 {
			c.sendUp(gen, frames...)
		}
	}
	c.sendApp(map[string]any{"type": "skydive_state", "state": sk.snapshot()})
}

// flushSkydiveVideo drains the bounded video queue into the upstream wire, which already applied drop-oldest and
// adaptive rate limits when the frames were submitted.
func (c *conversation) flushSkydiveVideo() {
	sk := c.skydiveCall()
	if sk == nil {
		return
	}
	c.mu.Lock()
	w := c.w
	c.mu.Unlock()
	vw, ok := w.(VideoInputWire)
	if !ok {
		return
	}
	for {
		frame, ok := sk.popVideo()
		if !ok {
			return
		}
		encoded, err := vw.videoFrame(frame)
		if err != nil {
			continue
		}
		c.sendUp(-1, encoded)
	}
}

// skydiveMachine resolves the machine a voice Skydive mode/stop frame applies to without assuming a live-call entry.
func (c *conversation) skydiveMachine(explicit string) string {
	if explicit != "" {
		return explicit
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.target != nil && c.target.MachineID != "" {
		return c.target.MachineID
	}
	if c.live != nil {
		return c.live.machine
	}
	return ""
}
