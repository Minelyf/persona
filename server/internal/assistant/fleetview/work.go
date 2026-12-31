package fleetview

import (
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetstate"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// workTurnGrace is the tolerance for an agent's report TurnAt versus the session's updated-at timestamp: the two
// clock the same turn within two seconds (the root's agentdelivery.SameTurn rule).
const workTurnGrace = 2 * time.Second

// wakeGrace is how late a reported wake may be and still count: the Agents business sends what is due within its
// tick, and tries again a minute later when the machine was away.
var wakeGrace = 5 * time.Minute

// SameTurn reports whether a session update belongs to the reported turn: the two timestamps the same turn within
// workTurnGrace. It mirrors agentdelivery.SameTurn without making the library view package depend on the application
// delivery package.
func SameTurn(updatedAt, turnAt time.Time) bool {
	d := updatedAt.Sub(turnAt)
	return d > -workTurnGrace && d < workTurnGrace
}

// WorkShown reports whether a stored work state is one the lists are told of. One with a phase, and one without that
// has a closeout: the turn stays Unread (fleetstate.WorkState goes by the phase) and its row says why nobody calls it
// finished. An empty phase is what every client already draws as a plain line, where a new phase value would be
// unknown to them.
func WorkShown(w *proto.WorkState) bool {
	return w.Phase != "" || w.Closeout != nil
}

// TransientReported is a pending continuation or a transient failure with a retry budget to report.
func TransientReported(w proto.WorkState) bool {
	return w.Phase == proto.WorkBlocked && w.On == proto.WaitTransient && !w.Deferred && w.RetiredAt.IsZero() &&
		(!w.WakeAt.IsZero() || w.Max > 0)
}

// WorkOf is sess's work state for the lists: reported is what the Agents business reported for its latest turn (nil:
// nothing), asking the pending interactions of its machine, by session. The caller normalizes reported (unsupported
// user waits) on its own copy before calling.
func WorkOf(l i18n.Lang, sess proto.Session, reported *proto.WorkState, asking map[string]proto.Interaction) *proto.WorkState {
	if sess.Assistant || sess.Status == proto.StatusOffline {
		return nil
	}
	if sess.Status == proto.StatusWorking {
		return &proto.WorkState{Phase: proto.WorkWorking}
	}
	ix, asks := asking[sess.SessionID]
	if asks && ix.ToolName != assistantwire.WorkCardTool { // the agent asks itself: that is what it waits for
		return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: InteractionWorkLine(l, ix)}
	}
	if sess.Status == proto.StatusBlocked && !asks {
		return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: i18n.T(l, "hub-agents_link.screen")}
	}
	// Unreadable history retains identity, not evidence of a stopped turn.
	// Replaying cached work here would manufacture a task follow-up.
	if sess.Status == proto.StatusUnknown && sess.Capabilities != nil && !sess.Capabilities.Read {
		return nil
	}
	if reported == nil || !WorkShown(reported) || !SameTurn(sess.UpdatedAt, reported.TurnAt) && !fleetstate.WorkStands(&sess, reported) {
		return nil
	}
	w := *reported
	if w.InteractionID != "" && (!asks || ix.ID != string(w.InteractionID)) {
		w.InteractionID = "" // answered, withdrawn, or not shown yet
	}
	if !WorkShown(&w) {
		return nil
	}
	if !w.WakeAt.IsZero() && time.Since(w.WakeAt) > wakeGrace {
		w.WakeAt = time.Time{} // long overdue: nobody is waking it, it is no wait that ends by itself
	}
	if !w.ResetsAt.IsZero() && w.On == proto.WaitExternal && w.WakeAt.IsZero() && !sess.TurnErrorResumes && w.Wait == "" {
		// A usage-limit wait nothing ends (no continue set: auto_continue off, or dropped; a CLI that does not go on by
		// itself): it names what it waits for, so the lists keep it for the user, not as a wait that ends by itself.
		w.Wait = w.Line
	}
	if sess.Status == proto.StatusInterrupted && SelfWakes(&w) {
		// Its process is gone (a node restart is behind it, node/interrupted.go): a wait only that process ends (its
		// background tasks, a /loop, its CLI going on after a limit) never ends, and the task would read "waiting"
		// forever instead of stopped (#5124).
		return nil
	}
	return &w
}

// SelfWakes: w is a wait the agent ends by itself, with nothing the manager sends: fleetstate.ManagerWaits without a
// wake.
func SelfWakes(w *proto.WorkState) bool {
	return fleetstate.ManagerWaits(w) && w.WakeAt.IsZero()
}

// JustFinished: the triage found sess's turn done while nobody had seen it (fleetstate.WorkState took it out of
// Unread), and the turn ended after since. The apps list it as Just finished till the window passes
// (docs/protocol/agent-states.md "Just finished", #9751). One a /loop wakes again is Waiting instead.
func JustFinished(sess proto.Session, since time.Time) bool {
	w := sess.Work
	return sess.State == proto.StateIdle && w != nil && w.Phase == proto.WorkDone && sess.Loop == nil && fleetstate.EndedAt(sess).After(since)
}
