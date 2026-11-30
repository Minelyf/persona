package hub

import (
	"maps"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// APNs interruption levels (UNNotificationInterruptionLevel) a "needs you" push may carry (#18008, HIG-072). Only
// time-sensitive breaks through the user's Focus, so it is kept for what truly cannot wait; quiet hours and quiet
// attention mode still hush every one of them to passive afterwards (hushed, quiethours.go).
const (
	interruptionPassive       = "passive"
	interruptionActive        = "active"
	interruptionTimeSensitive = "time-sensitive"
)

// cardInterruption is the interruption level of a card's push at push level (assistantwire.LevelP0…P2; "" is a card's
// own, P0): time-sensitive only for a P0 card that holds an agent on the user's approval (a tool permission, or a
// dialog on the computer's screen, where the agent cannot go on until someone answers); active for a routine question,
// plan or form and for a P1 escalation; passive for a P2 card, which is background news.
func cardInterruption(level string, ix proto.Interaction) string {
	switch level {
	case assistantwire.LevelP2:
		return interruptionPassive
	case assistantwire.LevelP1:
		return interruptionActive
	}
	if blocksOnApproval(ix) {
		return interruptionTimeSensitive
	}
	return interruptionActive
}

// blocksOnApproval reports whether a card is an urgent blocking approval: a permission or a screen dialog. Questions,
// plans and MCP forms can wait for the user to get to them, as can the manager's decisions on an agent's behalf.
func blocksOnApproval(ix proto.Interaction) bool {
	if ix.ToolName == workCardTool {
		return false
	}
	return ix.Kind == proto.IxPermission || ix.Kind == proto.IxScreen
}

// interruptionDecide is the interruption level of a to-do decision's push: the owner's call but no emergency (the
// manager only sends them at P0 or P1, decisionPushLevel), so active; the decision waits in Needs you either way.
const interruptionDecide = interruptionActive

// summaryInterruption is the interruption level of an assistant push (assistantwire.NotifyPush) the manager marked
// P2 itself: an informational summary arrives in Notification Center without lighting the screen. "" for every other
// push: the payload names none, and APNs delivers it as active, as before.
func summaryInterruption(policy pushPolicy) string {
	if policy.kind == assistantwire.NotifyPush && policy.level == assistantwire.LevelP2 && !policy.derivedLevel {
		return interruptionPassive
	}
	return ""
}

// withInterruption is payload with its aps naming level; payload itself when level is "" or it has no aps.
func withInterruption(payload map[string]any, level string) map[string]any {
	aps, ok := payload["aps"].(map[string]any)
	if !ok || level == "" {
		return payload
	}
	aps = maps.Clone(aps)
	aps["interruption-level"] = level
	payload = maps.Clone(payload)
	payload["aps"] = aps
	return payload
}
