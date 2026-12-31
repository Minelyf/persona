package assistant

import (
	"cmp"
	"context"
	"github.com/nwverse/persona/server/internal/assistant/supervisequeue"
	"github.com/nwverse/persona/server/internal/proto"
	"slices"
	"time"
)

// supervisorRelayEscalateAfter bounds how long an actionable supervision relay waits for an assigned Assistant
var supervisorRelayEscalateAfter = 30 * time.Minute

type staleSupervisorRelay struct {
	to  string
	msg relayMsg
}

func (s *Service) leadOutage(ctx context.Context, machine string, row *proto.Session, now time.Time) supervisequeue.LeadOutage {
	if row.TurnErrorCode != proto.TurnErrorUpstreamUnavailable || !s.supervisionRoleOf(ctx, row.SessionID).IsLeader() || s.convswitch().HasPendingBatch(row.SessionID) {
		return supervisequeue.LeadOutage{}
	}
	return supervisequeue.ConfirmedLeadOutage(ctx, machine, row, now, s.models(), s.convswitch().LimitFallbackSnapshot)
}

// escalateStaleSupervisorRelays covers queues whose recipient cannot appear in an ordinary session-list drain.
func (s *Service) escalateStaleSupervisorRelays(ctx context.Context, now time.Time) {
	here := s.settings(ctx)
	if here.Main == "" || here.MachineID == "" {
		return
	}
	var stale []staleSupervisorRelay
	var ids []string
	b, held := &s.relays, relayQueues{s}.Held
	s.superviseOutbox().Read(ctx, func(queues map[string][]relayMsg, _ map[string]superviseSignal) {
		for msg, signals := range queuedSupervision(queues) {
			if to := msg.to; to != here.Main && to != here.BackgroundSupervisor && !held(to) && !msg.Withdrawn && msg.TriedAt.IsZero() && msg.DoubtedAt.IsZero() && msg.Looks == 0 && msg.LookAfter.IsZero() && !msg.Due.After(now) && !b.tries.InDoubt(relayMsgID(to, msg.relayMsg)) && slices.ContainsFunc(signals, func(g superviseSignal) bool { return g.waitsOnDecision() && g.Todo != "" }) && !msg.decisionSince().IsZero() {
				stale = append(stale, staleSupervisorRelay{to: to, msg: msg.relayMsg})
				ids = append(ids, to)
			}
		}
	})
	if len(stale) == 0 {
		return
	}
	list, missing, rows := supervisequeue.SupervisorRows(ctx, here.MachineID, s.assistantMachines(ctx, here), ids, s.sessions, s.canonical, func(id string) (string, string) {
		home := s.directionMachine(ctx, here, id)
		return home, s.logicalExecutionMachine(ctx, home, id)
	})
	changed := false
	for _, candidate := range stale {
		to, guardFallback, seenRev := candidate.to, false, uint64(0)
		queuedAt := candidate.msg.decisionSince()
		machine := cmp.Or(rows[to].MachineID, s.conversationMachine(ctx, to, ""), here.MachineID)
		if row, ok := rows[to]; ok && !missing[to] && !s.refusalCloses(ctx, machine, to) {
			outage := s.leadOutage(ctx, machine, &row, now)
			rev, ready := b.holdCallbacks.CheckSupervisorEscalation(ctx, machine, &row, outage, queuedAt, now, supervisorRelayEscalateAfter, s.convswitch().LimitFallbackSnapshot)
			if !ready {
				continue
			}
			guardFallback, seenRev = true, rev
		} else if now.Sub(queuedAt) < supervisorRelayEscalateAfter || (!missing[to] && !s.refusalCloses(ctx, machine, to)) {
			continue
		}
		_, _, keep := s.recheckQueuedDigestAt(ctx, to, candidate.msg, true, func(g superviseSignal) (superviseSignal, bool) {
			if !g.waitsOnDecision() || g.Todo == "" || s.recheckDigestTarget(ctx, here, g) != to || (guardFallback && !s.convswitch().LimitFallbackCommitAllowed(ctx, machine, to, seenRev)) {
				return g, false
			}
			seat, _ := s.activeSupervisor(ctx, to)
			private := s.noticePrivate(ctx, seat.Space, to)
			return superviseSignal{Todo: g.Todo, SpaceSlug: seat.Space, RaisedBy: to, Kind: sigDecide, To: here.Main, Unreachable: true, Recipient: to, Key: supervisequeue.EscalationKey(g.Todo, g.Kind, g.Key, private), Detail: supervisequeue.EscalationDetail(to, supervisorRelayEscalateAfter, g.Kind, g.Detail, private, sigDecide), At: g.At}, true
		})
		changed = changed || !keep
	}
	if changed {
		if mainMachine := here.mainRouteMachine(); s.sameMachine(mainMachine, here.MachineID) {
			s.drainRelays(here.MachineID, list)
		} else if mainList, err := s.sessions(ctx, mainMachine); err == nil {
			s.drainRelays(mainMachine, mainList)
		}
	}
}
