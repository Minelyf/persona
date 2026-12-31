package fleetinventory

import (
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetcount/fleetcountadapt"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// ViewQuietPrefs is the Agents display-prefs surface view attachment needs. agentprefs.Component implements it; the
// interface is declared here so fleetinventory does not import the prefs package (it imports fleetinventory).
type ViewQuietPrefs interface {
	ApplySnoozes(machine string, list []proto.Session, now time.Time) time.Time
	ProjectQuietUnread(
		machine string,
		list []proto.Session,
		now time.Time,
		ownerMsgAt func(id string) (time.Time, bool),
		protectedAssistant func(id string) (protected bool, known bool),
	) time.Time
}

// ProtectionFacts are the read-only report and settings facts AssistantProtected decides from. The root reads them
// under the report lock and supplies values through this named port; the decision stays here, with no callback back
// into the Service re-judging protection.
type ProtectionFacts interface {
	ProtectionMain() string
	ProtectionSupervisor() string
	ProtectionMainTitle() string
	ProtectionPins() []assistantwire.ConversationPin
	ProtectionProfile() *assistantwire.Profile
	ProtectionReportReady() bool
	ProtectionSettingsKnown() bool
	ProtectionInbox() map[string]bool
	ProtectionOriginWork() map[string]proto.WorkState
	ProtectionSessions() map[string]assistantwire.SessionView
}

// AttachViews attaches the view arrays for one machine's list: snooze and quiet-unread projection, supervision and
// mute flags, then the earliest due window of the snooze and quiet settle times. Archived rows take the mute flags
// only and never schedule a due window. cards are the pending interaction cards the views count.
func AttachViews(
	views *fleetcountadapt.Views,
	machine string,
	list []proto.Session,
	archived bool,
	now time.Time,
	cards []proto.Interaction,
	muteSessions, muteSpaces, muteAllowed []string,
	prefs ViewQuietPrefs,
	lastMessage func(id string) (time.Time, bool),
	facts ProtectionFacts,
) time.Time {
	if archived {
		views.Attach(list, func(sess *proto.Session) bool {
			return MutedAs(muteSessions, muteSpaces, muteAllowed, machine, sess.SessionID, sess.SpaceName)
		}, cards)
		return time.Time{}
	}
	snoozeDue := prefs.ApplySnoozes(machine, list, now)
	ProjectSupervision(list, facts.ProtectionOriginWork(), facts.ProtectionSessions())
	views.Attach(list, func(sess *proto.Session) bool {
		return MutedAs(muteSessions, muteSpaces, muteAllowed, machine, sess.SessionID, sess.SpaceName) || sess.IsSnoozedAt(now)
	}, cards)
	protected := func(id string) (bool, bool) {
		v, inBook := facts.ProtectionSessions()[id]
		_, ow := facts.ProtectionOriginWork()[id]
		return AssistantProtected(
			id, facts.ProtectionMain(), facts.ProtectionSupervisor(), facts.ProtectionMainTitle(),
			facts.ProtectionPins(), facts.ProtectionProfile(), facts.ProtectionReportReady(),
			facts.ProtectionSettingsKnown(), inBook, facts.ProtectionInbox()[id], ow, v,
		)
	}
	settleDue := prefs.ProjectQuietUnread(machine, list, now, lastMessage, protected)
	return EarliestDue(snoozeDue, settleDue)
}
