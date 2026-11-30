package state

import (
	"strings"

	"github.com/nwverse/persona/server/internal/domainkit/defect"
	"github.com/nwverse/persona/server/internal/domainkit/fail"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

// AskID is an ask id as state knows it. The zero AskID is no ask id; ParseAskID never makes one.
type AskID struct{ ask string }

// ParseAskID is the ask id raw names; empty text is invalid.
func ParseAskID(raw string) (out outcome.Of[AskID, Fail]) {
	if parts := askIDRule(nil, raw); len(parts) > 0 {
		return out.Err(invalidParts(parts))
	}
	return out.Ok(AskID{ask: raw})
}

// askIDRule adds what is wrong with raw as an ask id to parts.
func askIDRule(parts []fail.Invalid, raw string) []fail.Invalid {
	return wrong(parts, strings.TrimSpace(raw) != "", "state.ask.empty", "ask")
}

// Wire is the ask id as the wire carries it. Adapters only.
func (a AskID) Wire() string { return a.ask }

// WaitReference is a wait reference as state knows it. The zero WaitReference is no wait reference; ParseWaitTarget
// never makes one.
type WaitReference struct{ waitReference string }

// Wire is the wait reference as the wire carries it. Adapters only.
func (w WaitReference) Wire() string { return w.waitReference }

// WaitSource is a wait source as state knows it. The zero WaitSource is no wait source; ParseWaitTarget never makes
// one.
type WaitSource struct{ waitSource string }

// Wire is the wait source as the wire carries it. Adapters only.
func (w WaitSource) Wire() string { return w.waitSource }

// WaitTarget is a wait target as state knows it: its wait source and its wait reference. The zero WaitTarget is no wait
// target; ParseWaitTarget never makes one, and Accept raises a defect on it.
type WaitTarget struct {
	waitSource    WaitSource
	waitReference WaitReference
}

// WaitTargetVisitor is told the parts of a wait target.
type WaitTargetVisitor interface {
	VisitWaitTarget(waitSource WaitSource, waitReference WaitReference)
}

// ParseWaitTarget names the source and the stable reference of a wait.
func ParseWaitTarget(source, ref string) (out outcome.Of[WaitTarget, Fail]) {
	var parts []fail.Invalid
	parts = wrong(parts, strings.TrimSpace(source) != "", "state.wait_source.empty", "waitSource")
	parts = wrong(parts, strings.TrimSpace(ref) != "", "state.wait_reference.empty", "waitReference")
	if len(parts) > 0 {
		return out.Err(invalidParts(parts))
	}
	return out.Ok(WaitTarget{waitSource: WaitSource{source}, waitReference: WaitReference{ref}})
}

// Accept tells v the parts of the wait target; the zero WaitTarget is a defect.
func (w WaitTarget) Accept(v WaitTargetVisitor) {
	if w == (WaitTarget{}) {
		defect.Raise("state.WaitTarget.Accept", "the zero WaitTarget")
	}
	v.VisitWaitTarget(w.waitSource, w.waitReference)
}

// CanWait is an owner's optional follow-up policy. The zero CanWait is an immediate owner decision.
type CanWait struct{ canWait bool }

// CanWaitNo is an immediate owner decision.
func CanWaitNo() CanWait { return CanWait{} }

// CanWaitYes is an owner decision that can wait.
func CanWaitYes() CanWait { return CanWait{canWait: true} }

// Wire is the explicit can_wait flag. Adapters only.
func (c CanWait) Wire() bool { return c.canWait }
