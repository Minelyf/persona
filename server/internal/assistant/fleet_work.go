package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetstate"
	"github.com/nwverse/persona/server/internal/assistant/fleetview"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// Where each agent stands in its work as the session lists show it (docs/assistant/agent-work.md "Model"): what the Agents
// business reported for its latest turn while it is still stopped on it, what it shows while it works or asks.

// decorateWork puts on sess (decorated but for its work) where it stands in its work, and the state that follows.
// asking is the machine's pending interactions by session (an agent's own before the manager's card); a done turn
// nobody has seen that ended after finishedSince is Just finished (#9751). The decision lives in fleetview.WorkOf;
// the root keeps the report lookup, the unsupported-wait normalization shared with the Agents write path and the
// state transition that follows it.
func (s *Service) decorateWork(mid string, sess *proto.Session, asking map[string]proto.Interaction, finishedSince time.Time) {
	r := &s.fleet.rep
	r.mu.RLock()
	on := r.workOn
	reported, ok := r.work[[2]string{mid, sess.SessionID}]
	r.mu.RUnlock()
	if !on && !(ok && fleetview.TransientReported(reported) && sess.Status != proto.StatusWorking && sameTurn(*sess, reported.TurnAt)) {
		return // the triage off: only mechanical retry states are reported
	}
	var e *proto.WorkState
	if ok {
		e = &reported
	}
	sess.Work = workOf(s.lang(context.Background()), *sess, e, asking)
	unread := sess.State == proto.StateUnread
	sess.State = fleetstate.WorkState(sess.State, sess.Work)
	if unread && fleetview.JustFinished(*sess, finishedSince) {
		sess.Work.JustFinished = true // workOf's copy: the report keeps none
	}
}

// workOf is the root reader adapter over fleetview.WorkOf. It first applies the unsupported-user-wait cleanup the
// Agents write path shares (clearUnsupportedUserWait) to a copy of the report, which is what the list decoration has
// always shown; frozen task tests and fleet_sessions call this entry.
func workOf(lang i18n.Lang, sess proto.Session, reported *proto.WorkState, asking map[string]proto.Interaction) *proto.WorkState {
	if reported != nil {
		copy := *reported
		clearUnsupportedUserWait(&copy, lang)
		reported = &copy
	}
	return fleetview.WorkOf(lang, sess, reported, asking)
}

// noteFinishedDue keeps when machine's list, as decorated to be told, has its first Just finished row run out (zero:
// none has one).
func (s *Service) noteFinishedDue(machine string, due time.Time) {
	f := &s.fleet
	f.shownMu.Lock()
	defer f.shownMu.Unlock()
	if due.IsZero() {
		delete(f.finishedDue, machine)
		return
	}
	if f.finishedDue == nil {
		f.finishedDue = map[string]time.Time{}
	}
	f.finishedDue[machine] = due
}

// republishFinished tells the hub again each machine's list whose first Just finished row ran out of its window by
// now: nothing else tells a list again when only time passes, and the apps would keep listing the row as Just
// finished (#9751). The list told notes the machine's next one; a machine gone notes none.
func (s *Service) republishFinished(now time.Time) {
	f := &s.fleet
	f.shownMu.Lock()
	var due []string
	for m, at := range f.finishedDue {
		if !now.Before(at) {
			due = append(due, m)
			delete(f.finishedDue, m)
		}
	}
	f.shownMu.Unlock()
	for _, m := range due {
		s.publishSessions(m)
	}
}

// decorateAwaits is the root reader adapter for the fleetstate projection of the
// same name (#5096); the ask-text memo stays root-owned.
func decorateAwaits(sess *proto.Session, asks fleetstate.AsksReader) {
	fleetstate.DecorateAwaits(sess, fleetstate.AskTextFunc(asks.Of))
}
