package logicalhistory

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/assistant/conversationhistory"
	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
)

// Retained input keeps the machine and native session of the segment that refused it. This index maps those physical
// keys back to the public logical root without guessing between same-named roots.
type retainedInputRootIndex struct {
	rows        []db.LogicalConversation
	index       map[[2]string]*db.LogicalConversation
	aliases     func(string) []string
	sameMachine func(string, string) bool
}

func (c *Component) retainedInputRootIndex(useLastGood bool) (*retainedInputRootIndex, error) {
	if _, ok := c.host.Store().(LogicalConversationStore); !ok {
		return nil, nil
	}
	rows, index, err := c.ReadLogicalIndex(useLastGood, true)
	if err != nil {
		return nil, err
	}
	physical := c.PhysicalDevices()
	return &retainedInputRootIndex{
		rows:  rows,
		index: index,
		aliases: func(machine string) []string {
			return conversationhistory.PhysicalAliases(physical, machine)
		},
		sameMachine: func(a, b string) bool {
			return conversationhistory.SamePhysicalMachine(physical, a, b)
		},
	}, nil
}

// resolve accepts a physical (machine, session) pair, a public root id on one of its machines, or (with an empty
// machine) a session id that identifies exactly one logical conversation.
func (ix *retainedInputRootIndex) resolve(machine, session string) (*db.LogicalConversation, error) {
	if ix == nil || session == "" {
		return nil, nil
	}
	if machine != "" {
		c, err := conversationhistory.IndexLookup(ix.index, ix.aliases)(machine, session)
		if err != nil {
			return nil, err
		}
		if c != nil && !c.Deleted {
			return c, nil
		}
	}
	var found *db.LogicalConversation
	for i := range ix.rows {
		c := &ix.rows[i]
		if c.Deleted {
			continue
		}
		if machine != "" && !ix.machineBelongs(c, machine) {
			continue
		}
		if c.SessionID != session && !slices.ContainsFunc(c.Segments, func(seg logwire.Segment) bool {
			return seg.SessionID == session
		}) {
			continue
		}
		if found != nil && (found.MachineID != c.MachineID || found.SessionID != c.SessionID) {
			return nil, nil
		}
		found = c
	}
	if found != nil || machine == "" {
		return found, nil
	}
	// A very old record may name the public session but a computer that no longer appears in the durable segment
	// list. The public id alone is enough only while it names exactly one live root.
	var root *db.LogicalConversation
	for i := range ix.rows {
		c := &ix.rows[i]
		if c.Deleted || c.SessionID != session {
			continue
		}
		if root != nil && root.MachineID != c.MachineID {
			return nil, nil
		}
		root = c
	}
	return root, nil
}

func (ix *retainedInputRootIndex) machineBelongs(c *db.LogicalConversation, machine string) bool {
	if ix.sameMachine(machine, c.MachineID) {
		return true
	}
	return slices.ContainsFunc(c.Segments, func(seg logwire.Segment) bool {
		return ix.sameMachine(machine, seg.MachineID)
	})
}

// PhysicalLogicalIndex resolves a physical session against an already loaded root/segment index using the physical
// machine aliases. All readers share the same fail-closed ambiguity rule.
func (c *Component) PhysicalLogicalIndex(index map[[2]string]*db.LogicalConversation, machine, session string) (*db.LogicalConversation, error) {
	physical := c.PhysicalDevices()
	return conversationhistory.IndexLookup(index, func(id string) []string {
		return conversationhistory.PhysicalAliases(physical, id)
	})(machine, session)
}

// RetainedInputRoot resolves a kept or held record for display. A last-good index keeps the bubbles visible during a
// transient store read failure.
func (c *Component) RetainedInputRoot(_ context.Context, machine, session string) (*db.LogicalConversation, error) {
	ix, err := c.retainedInputRootIndex(true)
	if err != nil || ix == nil {
		return nil, err
	}
	return ix.resolve(machine, session)
}

// LogicalInputConversation is the undelivered component's fail-closed resolver for Retry and Delete. Actions do not
// use a stale last-good index: an unreadable or ambiguous mapping must not act on a same-named record elsewhere.
func (c *Component) LogicalInputConversation(_ context.Context, machine, session string) (*db.LogicalConversation, error) {
	ix, err := c.retainedInputRootIndex(false)
	if err != nil || ix == nil {
		return nil, err
	}
	return ix.resolve(machine, session)
}
