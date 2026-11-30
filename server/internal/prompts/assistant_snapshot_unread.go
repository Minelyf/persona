package prompts

// UnreadAsking are the unread agents that stopped on the user's decision (SnapshotAgent.AsksUser), the ones whose rows
// the snapshot keeps.
func (s Snapshot) UnreadAsking() []SnapshotAgent {
	var out []SnapshotAgent
	for _, a := range s.Unread {
		if a.AsksUser {
			out = append(out, a)
		}
	}
	return out
}
