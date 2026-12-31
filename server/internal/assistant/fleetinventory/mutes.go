package fleetinventory

import (
	"slices"

	"github.com/nwverse/persona/server/internal/proto"
)

// MutedAs reports whether pushes about this session are off under the hub's mute snapshot: the agent itself or its
// space is muted, and an entry in allowed turns a session back on inside a muted space. The snapshot is the hub's
// settings as fleet.mutes handed them over; the root owns the mutex and the last snapshot, so this function only
// decides from the values it is given.
func MutedAs(sessions, spaces, allowed []string, machineID, sessionID, space string) bool {
	if len(sessions) == 0 && len(spaces) == 0 {
		return false
	}
	key := machineID + "/" + sessionID
	if slices.Contains(sessions, key) {
		return true
	}
	if slices.Contains(allowed, key) { // turned back on inside a muted space
		return false
	}
	return space != "" && slices.Contains(spaces, machineID+"/"+space)
}

// MutedSessions are those of list whose pushes are off under the same snapshot (the manager opens no card for them).
func MutedSessions(sessions, spaces, allowed []string, machineID string, list []proto.Session) []string {
	out := []string{}
	for _, sess := range list {
		if MutedAs(sessions, spaces, allowed, machineID, sess.SessionID, sess.SpaceName) {
			out = append(out, sess.SessionID)
		}
	}
	return out
}
