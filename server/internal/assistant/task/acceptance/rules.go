package acceptance

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/acceptfeedback"
	"github.com/nwverse/persona/server/internal/assistant/askround"
	"github.com/nwverse/persona/server/internal/assistant/cardburst"
	"github.com/nwverse/persona/server/internal/assistant/directionwake"
	"github.com/nwverse/persona/server/internal/assistant/task/permconfirm"
	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// AgentLink is the membership timeline of one Agent linked to a to-do, as acceptance rules read it.
type AgentLink struct {
	machineID   string
	sessionID   string
	aliases     []string
	linkedAt    time.Time
	releasedAt  *time.Time
	dismissedAt *time.Time
	startError  string
}

// NewAgentLink constructs an AgentLink from a to-do's Agent membership record.
func NewAgentLink(machineID, sessionID string, linkedAt time.Time, releasedAt, dismissedAt *time.Time, startError string) AgentLink {
	return AgentLink{
		machineID:   machineID,
		sessionID:   sessionID,
		linkedAt:    linkedAt,
		releasedAt:  releasedAt,
		dismissedAt: dismissedAt,
		startError:  startError,
	}
}

// Task is what the rounds' rules read of a to-do, as the caller last read it. The zero Task is one that is not known.
type Task struct {
	known                    bool
	doneAt, reopenedAt       *time.Time
	doneBy, state            string
	refusedAt                time.Time
	ownerPark                bool
	returned                 bool
	verifying                bool
	agents                   []AgentLink
	aliasInventoryIncomplete bool
}

// NewTask is a known to-do, closed at doneAt by doneBy (nil: open) and last reopened at reopenedAt.
func NewTask(doneAt, reopenedAt *time.Time, doneBy string) Task {
	return Task{known: true, doneAt: doneAt, reopenedAt: reopenedAt, doneBy: doneBy}
}

// WithAgents returns t with its linked Agent membership timeline.
func (t Task) WithAgents(agents []AgentLink) Task {
	t.agents = agents
	return t
}

// WithAgentLinks returns t with its Agent membership timeline extracted from agents.
func WithAgentLinks[T any](t Task, agents []T, extract func(T) AgentLink) Task {
	if len(agents) == 0 {
		return t
	}
	links := make([]AgentLink, len(agents))
	for i, ag := range agents {
		links[i] = extract(ag)
	}
	t.agents = links
	return t
}

// WithSessionAliases attaches unique machine-known session aliases to each matching AgentLink on machine
// so pre-upgrade receipts recording an alias primary ID still resolve their exact bound member row.
// When complete is false (listing failed or returned Incomplete=true), alias resolution stays uncertain
// instead of falsely treating an unresolved target as released.
func (t Task) WithSessionAliases(machine string, sessions []proto.Session, complete bool) Task {
	if !complete {
		t.aliasInventoryIncomplete = true
		return t
	}
	if machine == "" || len(t.agents) == 0 || len(sessions) == 0 {
		return t
	}
	out := slices.Clone(t.agents)
	changed := false
	for i := range out {
		if out[i].machineID != machine || out[i].sessionID == "" {
			continue
		}
		match := -1
		ambiguous := false
		for j := range sessions {
			if proto.SessionNamesID(sessions[j], out[i].sessionID) {
				if match >= 0 {
					ambiguous = true
					break
				}
				match = j
			}
		}
		if ambiguous {
			if out[i].releasedAt == nil && out[i].dismissedAt == nil {
				t.aliasInventoryIncomplete = true
			}
			continue
		}
		if match < 0 {
			continue
		}
		row := sessions[match]
		aliases := slices.Clone(out[i].aliases)
		add := func(id string) {
			if id != "" && id != out[i].sessionID && !slices.Contains(aliases, id) {
				aliases = append(aliases, id)
			}
		}
		add(row.SessionID)
		for _, alias := range row.Aliases() {
			add(alias)
		}
		if len(aliases) != len(out[i].aliases) {
			out[i].aliases = aliases
			changed = true
		}
	}
	if changed {
		t.agents = out
	}
	return t
}

// PriorAgentsOf snapshots active healthy Agent links on t when a decision answer is recorded,
// so refreshing an existing pre-answer helper is not misread as a new continuation session (#51106).
func PriorAgentsOf(t Task) []assistantwire.SessionRef {
	var out []assistantwire.SessionRef
	for _, ag := range t.agents {
		if ag.releasedAt == nil && ag.dismissedAt == nil && ag.startError == "" && ag.machineID != "" && ag.sessionID != "" {
			out = append(out, assistantwire.SessionRef{MachineID: ag.machineID, SessionID: ag.sessionID})
		}
	}
	return out
}

// Reviewed is t with what its supervision says: the review state; when its latest review did not accept the work (zero:
// it did, or there is none); whether an old owner-priority park is still on top of its reviews; whether its decision is
// back with its supervisor; and whether the owner is still to verify it, their recorded Pass included.
func (t Task) Reviewed(state string, refusedAt time.Time, ownerPark, returned, verifying bool) Task {
	t.state, t.refusedAt, t.ownerPark, t.returned, t.verifying = state, refusedAt, ownerPark, returned, verifying
	return t
}

// The verdicts of a conclusion. "" reads as done.
const (
	OutcomeDone   = "done"
	OutcomeCannot = "cannot"
	OutcomeDecide = "decide"
)

// earlierMost is how many cards of earlier rounds a task's ask remembers.
const earlierMost = 20

// PendingFeedback is a copy of the owner's feedback on a that is still being taken up.
func (a *Ask) PendingFeedback() *acceptfeedback.Round {
	if a == nil {
		return nil
	}
	return acceptfeedback.Pending(a.AskedAt, a.AcceptedAt, a.Feedback)
}

// Blocked: the recorded answer was refused by the Agent's computer before anything was typed (#25490).
func (a *Ask) Blocked() bool { return a.Answer != nil && a.Answer.Delivery == "blocked" }

// NeedsAliasLookup reports the target machine when a blocked receipt predates ProbeLinkSession
// and may need unique live session alias resolution to locate its bound member row.
func (a *Ask) NeedsAliasLookup() (string, bool) {
	if !a.Blocked() || a.Answer.ProbeMachine == "" || a.Answer.ProbeSession == "" || a.Answer.ProbeLinkSession != "" {
		return "", false
	}
	return a.Answer.ProbeMachine, true
}

// CacheSessionAliases memoizes per-machine session inventory lookups within a single projection pass
// (such as one GET /api/v1/todos list render) without caching across independent requests or resends.
func CacheSessionAliases(list func(string) ([]proto.Session, bool)) func(string) ([]proto.Session, bool) {
	type entry struct {
		sessions []proto.Session
		complete bool
	}
	var cache map[string]entry
	return func(machine string) ([]proto.Session, bool) {
		if e, ok := cache[machine]; ok {
			return e.sessions, e.complete
		}
		sessions, complete := list(machine)
		if cache == nil {
			cache = map[string]entry{}
		}
		cache[machine] = entry{sessions: sessions, complete: complete}
		return sessions, complete
	}
}

// WithLiveAliases enriches t with unique machine-known session aliases only when a needs alias lookup
// and t does not already carry a direct exact-ID match for the blocked target.
func WithLiveAliases(t Task, a *Ask, list func(string) ([]proto.Session, bool)) Task {
	if mid, ok := a.NeedsAliasLookup(); ok {
		if a.hasDirectTargetMatch(t, mid, a.Answer.ProbeSession, cmp.Or(a.AcceptedAt, a.AskedAt)) {
			return t
		}
		sessions, complete := list(mid)
		return t.WithSessionAliases(mid, sessions, complete)
	}
	return t
}

// DecisionOutcome returns the recorded answer's transport outcome, or empty when no receipt exists.
func (a *Ask) DecisionOutcome() (string, error, bool) {
	if a == nil || a.Answer == nil {
		return "", nil, false
	}
	delivery, err := a.Answer.Outcome()
	return delivery, err, true
}

func (a *Ask) blockedTarget() (machine, session string) {
	if a == nil {
		return "", ""
	}
	if a.Answer != nil && a.Answer.ProbeMachine != "" {
		if sid := cmp.Or(a.Answer.ProbeLinkSession, a.Answer.ProbeSession); sid != "" {
			return a.Answer.ProbeMachine, sid
		}
	}
	if a.Answer != nil && a.Answer.SourceMachine != "" && a.Answer.SourceSession != "" {
		return a.Answer.SourceMachine, a.Answer.SourceSession
	}
	if a.MachineID != "" && a.SessionID != "" {
		return a.MachineID, a.SessionID
	}
	return "", ""
}

func (a *Ask) matchesTargetLink(linkedAt time.Time) bool {
	if a == nil || a.Answer == nil || a.Answer.ProbeLinkedAt.IsZero() && a.Answer.TemporaryLinkedAt.IsZero() {
		return true
	}
	return a.Answer.MatchesLink(linkedAt)
}

const (
	targetNotFound = iota
	targetMatched
	targetUncertain
)

func (ag AgentLink) endedAt() time.Time {
	switch {
	case ag.releasedAt != nil && ag.dismissedAt != nil:
		if ag.releasedAt.Before(*ag.dismissedAt) {
			return *ag.releasedAt
		}
		return *ag.dismissedAt
	case ag.releasedAt != nil:
		return *ag.releasedAt
	case ag.dismissedAt != nil:
		return *ag.dismissedAt
	default:
		return time.Time{}
	}
}

func (a *Ask) isPriorAgent(mid, sid string) bool {
	if a == nil || len(a.PriorAgents) == 0 {
		return false
	}
	for _, p := range a.PriorAgents {
		if p.MachineID == mid && p.SessionID == sid {
			return true
		}
	}
	return false
}

func (a *Ask) hasDirectTargetMatch(t Task, mid, sid string, answerAt time.Time) bool {
	for _, ag := range t.agents {
		if ag.machineID != mid || ag.sessionID != sid {
			continue
		}
		if ag.releasedAt == nil && ag.dismissedAt == nil && a.matchesTargetLink(ag.linkedAt) {
			return true
		}
		ended := ag.endedAt()
		if ended.IsZero() || answerAt.IsZero() || ended.After(answerAt) {
			return true
		}
	}
	return false
}

func (a *Ask) resolveBlockedTarget(t Task, mid, sid string, answerAt time.Time) (int, int) {
	postExact, preExact := -1, -1
	hasActiveOnMachine := false
	for i, ag := range t.agents {
		if ag.machineID == mid && ag.releasedAt == nil && ag.dismissedAt == nil {
			hasActiveOnMachine = true
		}
		if ag.machineID != mid || ag.sessionID != sid {
			continue
		}
		if ag.releasedAt == nil && ag.dismissedAt == nil && a.matchesTargetLink(ag.linkedAt) {
			return i, targetMatched
		}
		ended := ag.endedAt()
		if ended.IsZero() || answerAt.IsZero() || ended.After(answerAt) {
			if postExact < 0 {
				postExact = i
			}
		} else if preExact < 0 {
			preExact = i
		}
	}
	if postExact >= 0 {
		return postExact, targetMatched
	}
	_, allowAlias := a.NeedsAliasLookup()
	if allowAlias {
		if t.aliasInventoryIncomplete && hasActiveOnMachine {
			return -1, targetUncertain
		}
		activeAlias, activeCount := -1, 0
		relAlias, relCount := -1, 0
		for i, ag := range t.agents {
			if ag.machineID != mid || !slices.Contains(ag.aliases, sid) {
				continue
			}
			if ag.releasedAt == nil && ag.dismissedAt == nil {
				activeAlias = i
				activeCount++
			} else {
				relAlias = i
				relCount++
			}
		}
		if activeCount == 1 {
			return activeAlias, targetMatched
		}
		if activeCount > 1 {
			return -1, targetUncertain
		}
		if preExact >= 0 {
			return preExact, targetMatched
		}
		if relCount == 1 {
			return relAlias, targetMatched
		}
		if relCount > 1 {
			return -1, targetUncertain
		}
	}
	if preExact >= 0 {
		return preExact, targetMatched
	}
	return -1, targetNotFound
}

func (a *Ask) blockedTargetActive(t Task, mid, sid string, answerAt time.Time) bool {
	if mid != "" && sid != "" {
		idx, state := a.resolveBlockedTarget(t, mid, sid, answerAt)
		return state == targetMatched && t.agents[idx].releasedAt == nil && t.agents[idx].dismissedAt == nil && a.matchesTargetLink(t.agents[idx].linkedAt)
	}
	for _, ag := range t.agents {
		if ag.releasedAt == nil && ag.dismissedAt == nil && !ag.linkedAt.After(answerAt) {
			return true
		}
	}
	return false
}

// BlockedSupersededByContinuation reports that a's blocked target session is no longer active on t
// and a newer active continuation session (linked after the decision was answered, without a start error,
// and not already active and healthy when the answer was recorded) has taken over the task (#51106).
// Pre-upgrade asks persisted without PriorAgentsKnown stay open conservatively so a refreshed pre-answer
// helper cannot clear them.
func (a *Ask) BlockedSupersededByContinuation(t Task) bool {
	if !a.Blocked() || !a.PriorAgentsKnown || !t.known || len(t.agents) == 0 {
		return false
	}
	answerAt := cmp.Or(a.AcceptedAt, a.AskedAt)
	if answerAt.IsZero() {
		return false
	}
	mid, sid := a.blockedTarget()
	targetIdx, state := -1, targetNotFound
	if mid != "" && sid != "" {
		targetIdx, state = a.resolveBlockedTarget(t, mid, sid, answerAt)
		if state == targetUncertain {
			return false
		}
		if state == targetMatched && t.agents[targetIdx].releasedAt == nil && t.agents[targetIdx].dismissedAt == nil && a.matchesTargetLink(t.agents[targetIdx].linkedAt) {
			return false
		}
	} else if a.blockedTargetActive(t, mid, sid, answerAt) {
		return false
	}
	for i, ag := range t.agents {
		if ag.releasedAt != nil || ag.dismissedAt != nil || ag.startError != "" {
			continue
		}
		recycledTarget := state == targetMatched && i == targetIdx && !a.matchesTargetLink(ag.linkedAt)
		if a.isPriorAgent(ag.machineID, ag.sessionID) && !recycledTarget {
			continue
		}
		if ag.linkedAt.After(answerAt) && !(state == targetMatched && i == targetIdx && a.matchesTargetLink(ag.linkedAt)) {
			return true
		}
	}
	return false
}

// BlockedTargetReleased reports that a's blocked target session is no longer active on t and cannot safely be retried:
// either it was dismissed or released at/after the answer, or an explicit target session is no longer present as a
// pre-answer released link (#51106). When alias inventory is incomplete or ambiguous, it returns false rather than
// falsely claiming release; BlockedReplayErr still blocks blind Resend.
func (a *Ask) BlockedTargetReleased(t Task) bool {
	if !a.Blocked() || !t.known {
		return false
	}
	answerAt := cmp.Or(a.AcceptedAt, a.AskedAt)
	mid, sid := a.blockedTarget()
	if mid != "" && sid != "" {
		idx, state := a.resolveBlockedTarget(t, mid, sid, answerAt)
		if state == targetUncertain {
			return false
		}
		if state == targetMatched {
			ag := t.agents[idx]
			if ag.releasedAt == nil && ag.dismissedAt == nil && a.matchesTargetLink(ag.linkedAt) {
				return false
			}
			if ag.dismissedAt == nil && ag.releasedAt != nil && !answerAt.IsZero() && ag.releasedAt.Before(answerAt) {
				return false
			}
		}
		return true
	}
	if a.blockedTargetActive(t, mid, sid, answerAt) {
		return false
	}
	for _, ag := range t.agents {
		if ag.dismissedAt != nil || ag.releasedAt != nil && (answerAt.IsZero() || !ag.releasedAt.Before(answerAt)) {
			return true
		}
	}
	return false
}

func (a *Ask) blockedTargetUncertain(t Task) bool {
	if !a.Blocked() || !t.known {
		return false
	}
	mid, sid := a.blockedTarget()
	if mid == "" || sid == "" {
		return false
	}
	_, state := a.resolveBlockedTarget(t, mid, sid, cmp.Or(a.AcceptedAt, a.AskedAt))
	return state == targetUncertain
}

// BlockedGuard reports whether an in-flight decision send may still proceed against t.
func (a *Ask) BlockedGuard(t Task) bool {
	return t.doneAt == nil && !a.Stale(t) && (!a.Blocked() || a.BlockedWaits(t) && !a.BlockedTargetReleased(t) && !a.blockedTargetUncertain(t))
}

// BlockedReplayErr classifies a blocked decision round for replay/retry callers: staleErr once the round no
// longer waits, releasedErr when its target session was released after the answer or cannot be resolved safely,
// or nil when retryable.
func (a *Ask) BlockedReplayErr(t Task, exists bool, staleErr, releasedErr error) error {
	if !a.Blocked() {
		return nil
	}
	if !exists || !a.BlockedWaits(t) {
		return staleErr
	}
	if a.BlockedTargetReleased(t) || a.blockedTargetUncertain(t) {
		return releasedErr
	}
	return nil
}

// BlockedSubmitErr maps a blocked submit's early-stop or guard refusal back to its stale/released error.
func (a *Ask) BlockedSubmitErr(t Task, exists bool, err error, early bool, completedErr, staleErr, releasedErr error) error {
	if !a.Blocked() {
		return nil
	}
	if early && err == nil || errors.Is(err, completedErr) {
		return a.BlockedReplayErr(t, exists, staleErr, releasedErr)
	}
	return nil
}

// BlockedWaits reports that a's recorded answer is still blocked for owner retry and has not been superseded by task
// completion, reopen, personal verification (user_check), terminal acceptance/cancellation, a later review round, or a
// continuation session taking over after the blocked target session was released (#48833, #51106).
func (a *Ask) BlockedWaits(t Task) bool {
	return a.Blocked() && t.doneAt == nil && !a.Stale(t) &&
		t.state != "user_check" && t.state != "accepted" && t.state != "cancelled" &&
		!t.refusedAt.After(a.AskedAt) &&
		!a.BlockedSupersededByContinuation(t)
}

// Held: a decision that waits for a briefing to bring it to the owner.
func (a *Ask) Held() bool {
	return a != nil && a.IsDecision() && a.ForBriefing && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() && a.AgentReply == nil
}

// WaitFacts is what the wait rules (directionwake.WaitOver, WithOwner) read of a.
func (a *Ask) WaitFacts() directionwake.DecisionFacts {
	return directionwake.NewDecisionFacts(a.AskedAt, a.Deadline, a.DueAt, a.AcceptedAt, a.MainToldAt, a.AgentReply != nil, a.ForBriefing)
}

// answerable is Open less what is with somebody else: over, or back with its supervisor.
func (a *Ask) answerable(t Task) bool {
	return a.Open(t) && !a.Ended(t, "") && a.RecheckAt.IsZero() && !t.returned
}

// Waits says that a, not passed, is still listed as waiting; one back with its supervisor only with returned.
func (a *Ask) Waits(t Task, policy string, returned bool) bool {
	return !a.Ended(t, policy) && !a.Stale(t) && (returned || a.RecheckAt.IsZero() && !t.returned)
}

// PassPending: the owner's Pass of this round is recorded, and what follows it (completion, ledger and verification
// writes) is not all done.
func (a *Ask) PassPending(t Task) bool {
	return a != nil && !a.AskedAt.IsZero() && !a.AcceptedAt.IsZero() && !a.Conclusion && !a.ByAssistant && !a.BySupervisor &&
		t.verifying && !a.Stale(t)
}

// reminderDue: a card again only for an ask that has a card; a card-less one (NoCard) is listed by the briefing and the
// board, and so is a conclusion: it was pushed once, and the next pushes are the briefing's (#1226).
func (a *Ask) reminderDue(today time.Time) bool {
	return a != nil && a.MessageID != "" && !a.Conclusion && a.AcceptedAt.IsZero() && a.AskedAt.Before(today) && a.RemindedAt.Before(today)
}

// DeadlineDue: decision a waits past its deadline and was not handled yet.
func (a *Ask) DeadlineDue(now time.Time) bool {
	return a != nil && a.IsDecision() && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() && a.AgentReply == nil && !a.Deadline.IsZero() && a.DueAt.IsZero() &&
		a.RecheckAt.IsZero() && !now.Before(a.Deadline)
}

// takesDefault says the hub may answer a with its recommendation now that its deadline passed. A recommendation that
// only the owner's press can grant is never taken.
func (a *Ask) takesDefault(now time.Time) bool {
	return a.IsDecision() && a.Reversible && !a.Deadline.IsZero() && a.DueAt.IsZero() && !now.Before(a.Deadline) &&
		!a.IsFindingDrop() && !permconfirm.GrantsByPress(a.Options, a.Recommend)
}

// earlierCards are the cards of a and of the rounds before it, dead once another round takes a's place.
func (a *Ask) earlierCards() []string { return lastOf(slices.Concat(a.Earlier, a.Messages)) }

// cardOfEarlier keeps card mid, which landed after its round had ended, as an earlier round's.
func (a *Ask) cardOfEarlier(mid string) {
	a.Earlier = lastOf(append(slices.Clone(a.Earlier), mid))
}

func lastOf(cards []string) []string { return cards[max(0, len(cards)-earlierMost):] }

// keepPrepared keeps on the ledger's ask what was readied on a copy for its card, whether or not the card went out.
func (a *Ask) keepPrepared(prepared *Ask, visualUpdated bool) {
	if visualUpdated {
		a.VisualEvidence = prepared.VisualEvidence.Clone()
	}
	if prepared.IsDecision() {
		a.Story = prepared.Story
	}
}

// toldByBriefing: a briefing brought decision a to the owner now, on its card or in its list. It counts as the push that
// was due: one that waited for a briefing, one whose push did not go out, and one that came back from its supervisor.
func (a *Ask) toldByBriefing() {
	if a.ForBriefing || a.Unpushed || !a.RaisedAt.IsZero() {
		a.ForBriefing, a.Unpushed, a.PushedAt = false, false, time.Now().UTC()
	}
}

// NeverDefault: a decision of this why_owner is never taken by default: it cannot be undone, or other people will see it.
func NeverDefault(why string) bool {
	return why == cardburst.WhyIrreversible || why == cardburst.WhyVisible
}

// NeverTaken: a has no deadline, and nothing but the owner's answer ends it. Waits: the owner keeps decisions like it
// waiting (assistant.direction_decisions_wait). Sends: its recommendation sends a follow-up message.
func (a *Ask) NeverTaken(waits, sends bool) bool {
	return a.Deadline.IsZero() && (waits || sends || a.IsFindingDrop() || permconfirm.GrantsByPress(a.Options, a.Recommend) ||
		NeverDefault(a.WhyOwner) || !a.RaisedAt.IsZero() || a.OutsideID != "" && !a.DefaultAllowed)
}

// DeadlineText is the line a's deadline adds to its card and push (askround.DecisionDeadlineText). Direction: a is about
// priority or acceptance. Only such a decision can be reminded at its deadline and then have its setting switched off, so
// only its line reads the handled deadline; every other kind keeps the line it had.
func (a *Ask) DeadlineText(l i18n.Lang, loc *time.Location, now time.Time, manual, direction, waits bool) string {
	handled := time.Time{}
	if direction {
		handled = a.DueAt
	}
	return askround.DecisionDeadlineText(l, loc, a.Deadline, handled, now, manual, a.Reversible && !a.IsFindingDrop(),
		permconfirm.GrantsByPress(a.Options, a.Recommend), waits)
}

// IsFindingDrop says that a asks whether to drop investigation findings.
func (a *Ask) IsFindingDrop() bool { return IsFindingDrop(a.Reason, a.Options) }

// IsFindingDrop says that question with options asks to drop investigation findings. Every answer to it, Keep
// included, is the owner's alone.
func IsFindingDrop(question string, options []assistantwire.TodoDecisionOption) bool {
	_, legacy := taskapp.FindingDropIDs(question)
	return legacy || slices.ContainsFunc(options, func(o assistantwire.TodoDecisionOption) bool { return len(o.DropsFindings) > 0 })
}

// How an answer in the owner's words went (Ask.TextDelivery): to the Agent, or recorded for the supervisor to follow up.
const (
	TextAgent    = "agent"
	TextRecorded = "recorded_for_supervisor"
)

// DecisionAgentReply is what the owner wrote about a decision in a chat instead of on its card.
type DecisionAgentReply struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	At        time.Time `json:"at"`
	ToldAt    time.Time `json:"told_at,omitzero"`
	Text      string    `json:"text,omitempty"`
	Handled   bool      `json:"handled,omitempty"`
	Closeout  string    `json:"closeout,omitempty"`
	// FromSupervisor marks a reply the owner wrote in a supervisor / direction conversation's
	// reverse-lookup path, rather than in the task's worker Agent chat. The restart sweep uses it
	// to rebuild the supervisor-specific routing (an explicit leader destination); records
	// written before this field existed stay false and keep the legacy no-To route.
	FromSupervisor bool `json:"from_supervisor,omitempty"`
}
