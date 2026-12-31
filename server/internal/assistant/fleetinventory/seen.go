package fleetinventory

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// SeenPromotions is the Agents unread-promotion book mark-seen consults: whether the receipt is stale and clearing the
// promotion after the list records the new seen time. agentprefs.Component implements it.
type SeenPromotions interface {
	StaleSeenReceiptFor(machine, session string, observedAt []time.Time, rowUpdatedAt time.Time, rowPresent bool) (time.Time, bool)
	ClearUnreadPromoted(ctx context.Context, machine, session string, seenAt, observedAt time.Time)
}

// SeenEffects are the root effects a successful mark-seen triggers: recording the seen event, republishing the list,
// telling a runtime node and marking owner cards seen. The book decides the sequence and the stale gate.
type SeenEffects interface {
	SessionSeen(ctx context.Context, machine, session string, at time.Time)
	Publish(machine string)
	TellRuntime(ctx context.Context, machine, session string, row proto.Session)
	MarkOwnerCardsSeen(ctx context.Context, machine, session string)
}

// MarkSeen records that the user saw one session after applying the stale-receipt gate, clears its unread promotion,
// then runs the root's notification effects in the same order. It returns false (without writes or effects) when the
// observed receipt is stale relative to the row. row is the listed row snapshot (zero when rowPresent is false).
func MarkSeen(
	ctx context.Context,
	list *SessionList,
	host ActivityHost,
	machine, session string,
	row proto.Session,
	rowPresent bool,
	observedAt []time.Time,
	promotions SeenPromotions,
	effects SeenEffects,
) bool {
	obs, stale := promotions.StaleSeenReceiptFor(machine, session, observedAt, row.UpdatedAt, rowPresent)
	if stale {
		return false
	}
	now := list.MarkRead(ctx, host, machine, session, time.Time{})
	promotions.ClearUnreadPromoted(ctx, machine, session, now, obs)
	effects.SessionSeen(ctx, machine, session, now)
	effects.Publish(machine)
	effects.TellRuntime(ctx, machine, session, row)
	effects.MarkOwnerCardsSeen(ctx, machine, session)
	return true
}
