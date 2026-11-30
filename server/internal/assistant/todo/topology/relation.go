package topology

import (
	"context"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/db"
)

type EdgeDisposition struct{ code uint8 }

func KeepEdge() EdgeDisposition     { return EdgeDisposition{1} }
func RetargetEdge() EdgeDisposition { return EdgeDisposition{2} }
func CancelEdge() EdgeDisposition   { return EdgeDisposition{3} }

// RelationCommand is one change to hierarchy, ownership and prerequisite bindings. Each
// touched edge has a disposition. Edges outside the command stay where they are.
type RelationCommand struct {
	create []relationChild
	edit   []relationEdit
	edges  []relationEdge
	source string
	target string
}

type relationChild struct {
	row   db.TodoRow
	links []repository.LinkInput
}

type relationEdit struct {
	row  db.TodoRow
	edit db.TodoEdit
}

type relationEdge struct {
	disposition EdgeDisposition
	before      db.TodoBlockerRow
	owner       string
	target      string
}

func (r *RelationCommand) Split(row db.TodoRow, source string, links []repository.LinkInput) {
	row.SplitFrom = source
	r.create = append(r.create, relationChild{row, links})
}

func (r *RelationCommand) Edit(row db.TodoRow, edit db.TodoEdit) {
	r.edit = append(r.edit, relationEdit{row, edit})
}

func (r *RelationCommand) Edge(edge db.TodoBlockerRow, action EdgeDisposition, owner, target string) {
	r.edges = append(r.edges, relationEdge{action, edge, owner, target})
}

func (r *RelationCommand) Merge(source, target string) {
	r.source, r.target = source, target
}

// RelationWriter publishes only after the surrounding topology transaction commits.
type RelationWriter interface {
	CreateRelationTodo(context.Context, db.TodoRow, []repository.LinkInput) error
	EditRelationTodo(context.Context, db.TodoRow, db.TodoEdit) error
	RelationBlockers() Edges
	ProjectRelationAfter(context.Context, string) error
	CloseRelationSource(context.Context, string, string) error
}

// Apply executes the same relation command for split, merge and reorganize.
func (r RelationCommand) Apply(ctx context.Context, w RelationWriter, at time.Time, newID func() string) error {
	edges := w.RelationBlockers()
	for _, child := range r.create {
		if err := w.CreateRelationTodo(ctx, child.row, child.links); err != nil {
			return err
		}
		if edges != nil && len(child.row.After) > 0 {
			if err := SetAfter(ctx, edges, child.row.ID, child.row.After, newID); err != nil {
				return err
			}
		}
	}
	for _, change := range r.edit {
		if err := w.EditRelationTodo(ctx, change.row, change.edit); err != nil {
			return err
		}
	}

	var project []string
	// Remove the old bindings first so cycle checks see the intended graph.
	for _, change := range r.edges {
		if change.disposition == KeepEdge() {
			continue
		}
		_, err := edges.Remove(ctx, change.before, change.disposition == CancelEdge())
		if err != nil {
			return err
		}
		if change.before.LegacyAfter {
			project = append(project, change.before.TodoID)
		}
	}
	for _, change := range r.edges {
		if change.disposition != RetargetEdge() {
			continue
		}
		edge := change.before
		if _, err := edges.Bind(ctx, db.TodoBlockerRow{
			ID: newID(), TodoID: change.owner, TargetRef: change.target, Kind: edge.Kind,
			ConditionJSON: edge.ConditionJSON, LegacyAfter: edge.LegacyAfter, CreatedAt: at,
		}); err != nil {
			return err
		}
		if edge.LegacyAfter {
			project = append(project, change.owner)
		}
	}
	slices.Sort(project)
	for _, id := range slices.Compact(project) {
		if err := w.ProjectRelationAfter(ctx, id); err != nil {
			return err
		}
	}
	if r.source != "" {
		return w.CloseRelationSource(ctx, r.source, r.target)
	}
	return nil
}

// Incoming loads active execution edges that a merge can rebind after the endpoint rows are locked.
func (w Write) Incoming(ctx context.Context, target string) ([]db.TodoBlockerRow, error) {
	return db.ListTodoIncomingBlockersTx(ctx, w.tx, target)
}

func (command *RelationCommand) PlanMergeEdges(ctx context.Context, st Edges, incoming []db.TodoBlockerRow) (int, error) {
	source, target := command.source, command.target
	if st == nil {
		return 0, nil
	}
	outgoing, err := st.Blockers(ctx, source)
	if err != nil {
		return 0, err
	}
	existing, err := st.Blockers(ctx, target)
	if err != nil {
		return 0, err
	}
	for _, edge := range incoming {
		if edge.TodoID == target {
			command.Edge(edge, CancelEdge(), "", "")
		} else if edge.TodoID != source {
			command.Edge(edge, RetargetEdge(), edge.TodoID, target)
		}
	}
	count := 0
	for _, edge := range outgoing {
		if edge.State != db.TodoBlockerStateActive {
			command.Edge(edge, KeepEdge(), "", "")
			continue
		}
		if edge.Kind == TodoDone && edge.TargetRef == target {
			command.Edge(edge, CancelEdge(), "", "")
			continue
		}
		command.Edge(edge, RetargetEdge(), target, edge.TargetRef)
		if !slices.ContainsFunc(existing, func(row db.TodoBlockerRow) bool {
			return row.State != db.TodoBlockerStateCancelled && row.Kind == edge.Kind &&
				SameTarget(row.Kind, edge.TargetRef, row.TargetRef)
		}) {
			count++
		}
	}
	return count, nil
}
