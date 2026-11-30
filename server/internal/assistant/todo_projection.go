package assistant

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/assistant/todo/projection"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// The To-dos view (#10226): what the manager works out for each to-do and for the list, by the pure projection in
// todo/projection (its rules: spec/fixtures/todo-view and spec/fixtures/todo-counts). This file is the adapter: it reads
// the to-dos as GET /api/v1/todos lists them, their runs' sessions and the owner's zone once per read, and hands them
// over as projection.Facts; the places also read the knowledge base's project titles. The routes call it once per read
// (todo_view_routes.go). The legacy triage (todo_triage.go) keeps placing to-dos for the direction tree and leader
// reports until they read the view.

// todoProjection is a list's facts and their views, each ranked within its section; facts[i] and views[i] are the
// list's i-th row.
type todoProjection struct {
	facts []projection.Facts
	views []assistantwire.TodoSummary
	waits []*assistantwire.TodoWait
}

// todoProjectionOf works out the view of every to-do of list at now. list holds the rows as GET /api/v1/todos lists
// them (formatTodo, with ask, decision_review and orphaned). The sessions read are those of the active runs of the
// to-dos the projection reads as open (a failed start included, whose runs still date its last activity), each
// computer asked once (todoRunSessions), and with them the pending cards of those runs (todoFactsOf).
func (s *Service) todoProjectionOf(ctx context.Context, list []listedTodo, now time.Time) todoProjection {
	cfg, _ := s.settingsLastGood(ctx)
	return s.projectTodoRows(ctx, list, now, nil, cfg)
}

// projectTodoRows is shared by list reads and view rechecks. For a subset, superseded supplies failed-start
// relationships from the whole list that the subset might not contain.
func (s *Service) projectTodoRows(ctx context.Context, list []listedTodo, now time.Time, superseded map[string]bool, cfg Settings) todoProjection {
	v2 := cfg.todosV2On()
	if v2 {
		reposByTodo := s.populateTodoRepoGates(ctx, list)
		populateTodoItemTypes(list, reposByTodo)
	}
	targets := s.populateTodoReadiness(ctx, list, v2)
	facts := s.todoFactsOf(ctx, list, zoneOf(cfg.Timezone))
	b := &s.tbriefs
	b.mu.Lock()
	for i := range facts {
		f := &facts[i]
		applyTodosV2FactsConfig(f, cfg)
		if len(targets) > 0 {
			if target, ok := targets[parkedBlockerTodoID(list[i].Todo)]; ok {
				f.Supervision.Parked.TargetTodo = &target
			}
		}
		f.Superseded = superseded[f.ID]
		if brief := b.briefs[b.links[f.ID].Brief]; brief != nil {
			contract := brief.contract()
			f.WorkModeNow, f.CompletionModeNow = contract.WorkMode, contract.CompletionMode
		}
	}
	b.mu.Unlock()
	views, waits := projection.ViewsAndWaits(facts, now)
	if v2 {
		for i := range views {
			if views[i].Phase == assistantwire.TodoPhaseDone {
				list[i].ActiveBlockers = nil
			}
		}
		populateTodoChildSummaries(list, views)
	}
	return todoProjection{facts: facts, views: views, waits: waits}
}

// populateTodoActiveBlockers uses the same gate as dispatch, with one bulk read of blocker rows.
// Callers invoke it for the v2 projection.
func (s *Service) populateTodoActiveBlockers(ctx context.Context, list []listedTodo) {
	s.populateTodoReadiness(ctx, list, true)
}

func (s *Service) populateTodoReadiness(ctx context.Context, list []listedTodo, v2 bool) map[wireids.TodoID]projection.BlockerTodo {
	type planRead struct {
		plan *TaskPlan
		err  error
	}
	type candidateRead struct {
		index     int
		task      *PlanTask
		readiness todoReadiness
		err       error
	}
	var ids []string
	plans := make(map[string]planRead)
	var queued map[string]*PlanTask
	var queuedErr error
	loadedQueued := false
	var candidates []candidateRead
	for i := range list {
		row := &list[i]
		row.ActiveBlockers, row.readinessWaits = nil, nil
		if v2 && s.todoBlockerDB() != nil {
			row.ActiveBlockers = []assistantwire.TodoActiveBlocker{}
		}
		if row.DoneAt != nil && row.StartError == "" {
			continue
		}
		candidate := candidateRead{index: i}
		if !todoHasActiveAgent(row.Todo) {
			if !loadedQueued {
				queued, queuedErr = s.queuedTodoTasks(ctx)
				loadedQueued = true
			}
			candidate.task, candidate.err = queued[row.ID], queuedErr
			if v2 && candidate.task == nil && candidate.err == nil && row.PlanID != "" {
				r, cached := plans[row.PlanID]
				if !cached {
					r.plan, r.err = s.loadPlan(ctx, row.PlanID)
					plans[row.PlanID] = r
				}
				switch {
				case r.err != nil && !errors.Is(r.err, errPlanNotFound):
					candidate.err = r.err
				case r.plan != nil && r.plan.State == planStarted:
					for index := range r.plan.Tasks {
						task := &r.plan.Tasks[index]
						if task.TodoID == row.ID {
							candidate.task = task
							break
						}
					}
				}
			}
		}
		task := candidate.task
		if !v2 && (task == nil || task.Queue == nil || len(task.BlockedByPR) == 0 && task.Queue.Key != blockerWaitQueueKey) {
			continue
		}
		ids = append(ids, row.ID)
		candidates = append(candidates, candidate)
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []db.TodoBlockerRow
	var readErr error
	if st := s.todoBlockerDB(); st != nil {
		rows, readErr = st.ListTodoReadinessBlockers(ctx, ids)
		if readErr != nil {
			s.logf("todo projection: read prerequisites: %v", readErr)
		}
	}
	byTodo := make(map[string][]db.TodoBlockerRow)
	for _, row := range rows {
		byTodo[row.TodoID] = append(byTodo[row.TodoID], row)
	}
	var targets map[wireids.TodoID]projection.BlockerTodo
	if v2 {
		targets = make(map[wireids.TodoID]projection.BlockerTodo)
	}
	for i := range candidates {
		candidate := &candidates[i]
		row := &list[candidate.index]
		candidate.err = errors.Join(candidate.err, readErr)
		if candidate.err == nil {
			var task PlanTask
			if candidate.task != nil {
				task = *candidate.task
			}
			candidate.readiness, candidate.err = s.evaluateTodoReadiness(ctx, row.Todo, task, byTodo[row.ID], v2)
		}
		if !v2 {
			continue
		}
		if id := parkedBlockerTodoID(row.Todo); id != "" {
			targets[id] = projection.BlockerTodo{}
		}
		for _, blocker := range candidate.readiness.active {
			if id := blockerTodoID(blocker.Kind, blocker.TargetRef); id != "" {
				targets[id] = projection.BlockerTodo{}
			}
		}
		for _, id := range candidate.readiness.after {
			targets[wireids.TodoID(id)] = projection.BlockerTodo{}
		}
	}
	s.resolveBlockerTodos(ctx, targets)

	for _, candidate := range candidates {
		row := &list[candidate.index]
		if candidate.err != nil {
			row.readinessWaits = []assistantwire.TodoWait{{Kind: assistantwire.TodoWaitKindExternalEvent,
				WaitingOn: i18n.T(s.lang(ctx), "assistant-tasks.checking_prerequisites")}}
			continue
		}
		s.applyTodoReadiness(ctx, row, candidate.readiness, targets, v2)
	}
	return targets
}

func (s *Service) applyTodoReadiness(ctx context.Context, row *listedTodo, readiness todoReadiness, targets map[wireids.TodoID]projection.BlockerTodo, v2 bool) {
	slices.SortFunc(readiness.active, func(a, b db.TodoBlockerRow) int {
		return strings.Compare(a.ID, b.ID)
	})
	if v2 && s.todoBlockerDB() != nil {
		row.After = nil
		for _, blocker := range readiness.active {
			if blocker.Kind == todoBlockerKindTodoDone {
				row.After = append(row.After, blocker.TargetRef)
			}
		}
		row.After = cleanIDs(row.After)
	}
	var waitedOn map[wireids.TodoID]bool
	for _, b := range readiness.active {
		view := assistantwire.TodoActiveBlocker{
			ID:        assistantwire.TodoBlockerID(b.ID),
			Kind:      wireBlockerKind(b.Kind),
			TargetRef: b.TargetRef,
			State:     assistantwire.TodoBlockerState(b.State),
			Attempts:  b.Attempts,
		}
		ref := b.TargetRef
		var target projection.BlockerTodo
		if v2 {
			target = targets[blockerTodoID(b.Kind, ref)]
			if target.ID != "" {
				view.TargetTitle, view.TargetStatus = target.Title, target.Status
				ref = target.ID.String()
			}
			row.ActiveBlockers = append(row.ActiveBlockers, view)
		}
		if slices.Contains(readiness.after, ref) {
			continue
		}
		if target.ID != "" {
			if waitedOn[target.ID] {
				continue
			}
			if waitedOn == nil {
				waitedOn = make(map[wireids.TodoID]bool)
			}
			waitedOn[target.ID] = true
		}
		row.readinessWaits = append(row.readinessWaits, activeBlockerWait(view))
	}
	for _, depID := range readiness.after {
		if v2 {
			row.readinessWaits = append(row.readinessWaits, projection.PrerequisiteWait(targets[wireids.TodoID(depID)]))
			continue
		}
		dep, _ := s.todoNow(depID)
		title := dep.Title
		if title == "" {
			title = i18n.T(s.lang(ctx), "assistant-tasks.waiting_for_linked_task")
		}
		row.readinessWaits = append(row.readinessWaits, assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindExternalEvent, WaitingOn: title})
	}
}

func blockerTodoID(kind, ref string) wireids.TodoID {
	ref = strings.TrimSpace(ref)
	if kind == todoBlockerKindTodoDone ||
		strings.HasPrefix(ref, "todo_") && len(ref) > len("todo_") && !strings.ContainsAny(ref, " \t\r\n/:\\?#") {
		return wireids.TodoID(ref)
	}
	return ""
}

func parkedBlockerTodoID(t Todo) wireids.TodoID {
	if sv := t.Supervision; sv != nil && sv.State == reviewParked && sv.Parked != nil &&
		sv.Parked.Handoff == nil && sv.Parked.Evidence != nil {
		return blockerTodoID("", sv.Parked.Evidence.Target)
	}
	return ""
}

// Resolve the labels once per read, including targets outside the current page or view recheck.
func (s *Service) resolveBlockerTodos(ctx context.Context, targets map[wireids.TodoID]projection.BlockerTodo) {
	if len(targets) == 0 {
		return
	}
	fallback := i18n.T(s.lang(ctx), "assistant-tasks.linked_task")
	s.todos.mu.RLock()
	for id := range targets {
		target := projection.BlockerTodo{ID: id, Title: fallback}
		if todo := s.todos.todos[id.String()]; todo != nil {
			if title := strings.TrimSpace(todo.Title); title != "" && title != id.String() {
				target.Title = title
			}
			switch {
			case todo.Cancelled():
				target.Status = assistantwire.TodoBlockerTargetCancelled
			case todo.closedForGood():
				target.Status = assistantwire.TodoBlockerTargetDone
			default:
				target.Status = assistantwire.TodoBlockerTargetOpen
			}
		}
		targets[id] = target
	}
	s.todos.mu.RUnlock()
	if _, extension := ctx.Value(extensionReaderKey{}).(extensionGrant); extension {
		ids := make([]string, 0, len(targets))
		for id, target := range targets {
			if target.Status != "" {
				ids = append(ids, id.String())
			}
		}
		if len(ids) == 0 {
			return
		}
		verdicts := s.todoVerdicts(ctx, ids, nil, nil)
		for id := range targets {
			if verdict, ok := verdicts[id.String()]; !ok || verdict != todoShown {
				targets[id] = projection.BlockerTodo{ID: id, Title: fallback}
			}
		}
	}
}

func activeBlockerWait(b assistantwire.TodoActiveBlocker) assistantwire.TodoWait {
	if b.TargetTitle != "" {
		return projection.PrerequisiteWait(projection.BlockerTodo{
			ID: wireids.TodoID(strings.TrimSpace(b.TargetRef)), Title: b.TargetTitle, Status: b.TargetStatus,
		})
	}
	label, u := projection.ExternalBlockerDisplay(b.TargetRef)
	kind := assistantwire.TodoWaitKindExternalEvent
	if b.Kind == assistantwire.TodoActiveBlockerKindExternalPR {
		kind = assistantwire.TodoWaitKindPrMerge
	}
	return assistantwire.TodoWait{Kind: kind, WaitingOn: label, URL: u}
}

// populateTodoRepoGates computes and attaches the weakest-link Target Repo delivery gate summary
// to each listed to-do that has bound repositories, and returns the loaded repository bindings by to-do ID.
// Callers must invoke this only when todos_v2 is enabled.
func (s *Service) populateTodoRepoGates(ctx context.Context, list []listedTodo) map[string][]repository.TaskRepository {
	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].ID
	}
	reposByTodo := s.loadOpenTodoRepositories(ctx, ids)
	if len(reposByTodo) == 0 {
		return reposByTodo
	}
	for i := range list {
		bound := reposByTodo[list[i].ID]
		if len(bound) == 0 {
			continue
		}
		list[i].RepoGate = projectRepoGate(list[i].Todo, bound)
	}
	return reposByTodo
}

func buildRepoGateInputs(t Todo, bound []repository.TaskRepository) []repoGateRepo {
	// Closeout settles the live gate. Cached PR observations remain available as history.
	if t.DoneAt != nil {
		return nil
	}
	return linkedRepoGateInputs(bound, repoGatePRObservations(t))
}

func repoGatePRObservations(t Todo) map[string]TodoPRStatus {
	prByURL := make(map[string]TodoPRStatus, len(t.OtherPRs)+1)
	for _, pr := range t.OtherPRs {
		if key := normalizeRepoGateURL(pr.URL); key != "" {
			prByURL[key] = pr
		}
	}
	if t.PRStatus != nil {
		if key := normalizeRepoGateURL(t.PRStatus.URL); key != "" {
			prByURL[key] = *t.PRStatus
		}
	} else if key := normalizeRepoGateURL(t.PRURL); key != "" {
		if _, exists := prByURL[key]; !exists {
			prByURL[key] = TodoPRStatus{URL: strings.TrimSpace(t.PRURL), State: "open"}
		}
	}
	return prByURL
}

// linkedRepoGateInputs takes membership from repository links and status from matching observations.
func linkedRepoGateInputs(bound []repository.TaskRepository, prByURL map[string]TodoPRStatus) []repoGateRepo {
	out := make([]repoGateRepo, 0, len(bound))
	for _, repo := range bound {
		repoKey := strings.TrimSpace(repo.SourceSnapshot.Identity.CanonicalURL)
		if repoKey == "" {
			repoKey = strings.TrimSpace(repo.RepoID)
		}
		repoLabel := strings.TrimSpace(repo.SourceSnapshot.Identity.Path)
		if repoLabel == "" {
			repoLabel = strings.TrimSpace(repo.DirectoryAlias)
		}
		if repoLabel == "" {
			repoLabel = repoKey
		}

		isTarget := len(repo.Links) == 0
		for _, l := range repo.Links {
			role := strings.TrimSpace(l.Role)
			if role == "" || role == repository.LinkRoleDelivery {
				isTarget = true
				break
			}
		}

		var prs []repoGatePR
		if isTarget {
			seenPRs := map[string]bool{}
			for _, l := range repo.Links {
				role := strings.TrimSpace(l.Role)
				if role == repository.LinkRoleReference || l.Kind != "pull_request" {
					continue
				}
				key := normalizeRepoGateURL(l.CanonicalURL)
				if key == "" || seenPRs[key] {
					continue
				}
				seenPRs[key] = true
				if obs, ok := prByURL[key]; ok {
					prs = append(prs, toRepoGatePR(l.CanonicalURL, obs))
				} else {
					prs = append(prs, repoGatePR{URL: l.CanonicalURL, State: "open"})
				}
			}
		}

		out = append(out, repoGateRepo{
			RepoKey:   repoKey,
			RepoLabel: repoLabel,
			IsTarget:  isTarget,
			PRs:       prs,
		})
	}
	return out
}

func toRepoGatePR(fallbackURL string, obs TodoPRStatus) repoGatePR {
	u := strings.TrimSpace(obs.URL)
	if u == "" {
		u = strings.TrimSpace(fallbackURL)
	}
	return repoGatePR{
		URL:       u,
		State:     obs.State,
		Draft:     obs.Draft,
		Review:    obs.Review,
		Checks:    obs.Checks,
		Conflicts: obs.Conflicts,
	}
}

func normalizeRepoGateURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if idx := strings.IndexAny(raw, "#?"); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.ToLower(strings.TrimRight(raw, "/"))
}

// applyTodosV2FactsConfig copies resolved todos_v2 projection SLA preferences onto f.
// When todos_v2 is off, f is untouched so legacy projection remains byte-for-byte identical.
func applyTodosV2FactsConfig(f *projection.Facts, cfg Settings) {
	if !cfg.todosV2On() {
		return
	}
	f.TodosV2 = true
	if h := cfg.todosV2PendingReviewSLAHours(); h == 0 {
		f.PendingReviewSLADisabled = true
	} else {
		f.PendingReviewSLAHours = h
	}
	if h := cfg.todosV2CanWaitSLAHours(); h == 0 {
		f.CanWaitSLADisabled = true
	} else {
		f.CanWaitSLAHours = h
	}
}

// hasParkInteractionLink says whether this park's projection must retain its workers' pending cards, even after release.
func hasParkInteractionLink(v *Supervision) bool {
	return v != nil && v.State == reviewParked && v.Parked != nil && v.Parked.Evidence != nil && v.Parked.Evidence.Kind == parkExternalEvent && v.Parked.Evidence.InteractionID != ""
}

// todoFactsOf are the rows of list as the projection reads them, with their active runs' sessions and those runs'
// pending cards (todoRunCards), which say what a run that asks is asking.
func (s *Service) todoFactsOf(ctx context.Context, list []listedTodo, loc *time.Location) []projection.Facts {
	want := map[string]map[string]bool{} // by computer, the session ids of the open to-dos' active runs
	for i := range list {
		t := &list[i]
		linked := hasParkInteractionLink(t.Supervision)
		if t.DoneAt != nil && t.StartError == "" {
			continue
		}
		for _, a := range t.Agents {
			if a.ReleasedAt != nil && !linked || a.DismissedAt != nil {
				continue
			}
			if want[a.MachineID] == nil {
				want[a.MachineID] = map[string]bool{}
			}
			want[a.MachineID][a.SessionID] = true
		}
	}
	sessions, failed := map[[2]string]proto.Session{}, map[string]bool{}
	for machine, ids := range want {
		l, err := s.todoRunSessions(ctx, machine, ids)
		if err != nil {
			failed[machine] = true
			continue
		}
		for _, c := range l {
			c.MachineID = machine
			sessions[[2]string{machine, c.SessionID}] = c
		}
	}
	cards := s.todoRunCards(want)
	facts := make([]projection.Facts, len(list))
	for i := range list {
		t := &list[i]
		linked := hasParkInteractionLink(t.Supervision)
		facts[i] = projectionFacts(*t, sessions, loc)
		if t.DoneAt != nil && t.StartError == "" {
			continue
		}
		for _, a := range t.Agents {
			if a.ReleasedAt != nil && !linked || a.DismissedAt != nil {
				continue
			}
			// A computer that did not answer lists nothing: its runs read as offline, and the to-do gets no Inactive
			// mark.
			facts[i].Unreached = facts[i].Unreached || failed[a.MachineID]
			facts[i].Interactions = append(facts[i].Interactions, cards[[2]string{a.MachineID, a.SessionID}]...)
		}
	}
	return facts
}

// todoRunCards are the pending cards of the sessions in want (by computer, the session ids), by computer and
// session, oldest first. A card of a space's conversation is marked Private on this copy, as the hub's push treats it
// (hub/push_payload.go askQuestion), so the view lets neither be answered from a row or a lock screen.
func (s *Service) todoRunCards(want map[string]map[string]bool) map[[2]string][]proto.Interaction {
	if len(want) == 0 {
		return nil
	}
	cards := s.pendingOf(want)
	for _, l := range cards {
		for i := range l {
			l[i].Private = l[i].Private || identity.InSpace(l[i].Cwd)
		}
		slices.SortFunc(l, func(a, b proto.Interaction) int {
			if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
	}
	return cards
}

// todoRunSessions are those of machine's sessions whose id is in want, each as the apps get it: the node's rows read
// as listedSession reads one, and for one the node no longer lists, the archive's row (archivedRow), which reads as
// offline as in the machine's whole list. Neither the computer's other sessions nor its archive's months of records
// are copied: a list read is on every GET /api/v1/todos. Without the fleet in this process, from the node's whole list
// (sessions). An error when the computer is not there or does not answer.
func (s *Service) todoRunSessions(ctx context.Context, machine string, want map[string]bool) ([]proto.Session, error) {
	if !s.fleetOn() || machine == DeviceAll {
		list, err := s.sessions(ctx, machine)
		if err != nil {
			return nil, err
		}
		kept := make([]proto.Session, 0, len(want))
		for i := range list {
			if want[list[i].SessionID] {
				kept = append(kept, list[i])
			}
		}
		return kept, nil
	}
	m, ok := s.fleetMachine(machine)
	if !ok {
		return nil, ErrNoDevice // as sessions.list says
	}
	mark := s.archiveMark()
	rows, _ := s.nodeSessionsWhere(m.ID, func(c *proto.Session) bool { return want[c.SessionID] })
	list, err := s.archivedListed(ctx, m.ID, s.decorateInventory(m.ID, rows, false), mark)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	if len(list) < len(want) {
		listed := make(map[string]bool, len(list))
		for i := range list {
			listed[list[i].SessionID] = true
		}
		for sid := range want {
			if listed[sid] {
				continue
			}
			row, found, err := s.archivedRow(ctx, m.ID, sid)
			if err != nil {
				s.logf("load agent archives: %v", err)
			}
			if found {
				list = append(list, row)
			}
		}
	}
	return s.deletionRows(ctx, machine, list, false), nil
}

// byID is the view of each to-do, by id.
func (p todoProjection) byID() map[string]assistantwire.TodoSummary {
	out := make(map[string]assistantwire.TodoSummary, len(p.views))
	for i, f := range p.facts {
		out[f.ID] = p.views[i]
	}
	return out
}

// counts are the list's numbers.
func (p todoProjection) counts() assistantwire.TodoCounts { return projection.Counts(p.facts, p.views) }

// sharedBlockers are prerequisites or external blockers shared by open to-dos when todos_v2 is enabled.
func (p todoProjection) sharedBlockers() []assistantwire.TodoSharedBlocker {
	return projection.SharedBlockers(p.facts, p.views)
}

// todoPlaces are the list's places, each project's titled by the knowledge base (todoProjectTitles).
func (s *Service) todoPlaces(ctx context.Context, p todoProjection) assistantwire.TodoPlaces {
	return projection.Places(p.facts, p.views, s.todoProjectTitles(ctx, p.facts))
}

// todoProjectTitles are the titles of the live projects the to-dos are in, by slug, as ownProject finds them; a
// project it does not find, or a knowledge base that cannot be read, leaves the place titled by its slug.
func (s *Service) todoProjectTitles(ctx context.Context, facts []projection.Facts) map[string]string {
	e, err := s.kbGet(ctx)
	if err != nil {
		return nil
	}
	out, looked := map[string]string{}, map[string]bool{}
	for _, f := range facts {
		if f.Project == "" || looked[f.Project] {
			continue
		}
		looked[f.Project] = true
		if p := ownProject(e, Todo{Project: f.Project}); p != nil && p.Name != "" {
			out[f.Project] = p.Name
		}
	}
	return out
}

// projectionFacts is listed row t as the projection reads it: the fields a decoder of the row's JSON would fill (the
// test TestProjectionFactsMatchTheList holds the two together), the sessions of its active runs, and the owner's zone.
func projectionFacts(t listedTodo, sessions map[[2]string]proto.Session, loc *time.Location) projection.Facts {
	linked := hasParkInteractionLink(t.Supervision)
	f := projection.Facts{ID: t.ID, Title: t.Title, DoneAt: t.DoneAt, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Origin: t.Origin, PlanID: t.PlanID, StartError: t.StartError, DoneBy: t.DoneBy, ReopenedAt: t.ReopenedAt,
		CancelledAt: t.CancelledAt, CancelledReason: t.CancelledReason, Quiet: t.Quiet, PRURL: t.PRURL,
		Phase: t.Phase, WaitState: t.WaitState, RuntimeAt: t.runtimeAt, ObservedWait: t.runtimeObservedWait,
		DueAt: t.DueAt, DueDate: t.DueDate, Priority: t.Priority, Project: t.Project, Kind: t.Kind, SeenAt: t.SeenAt,
		PartOf: t.PartOf, After: slices.Clone(t.After), Loc: loc}
	f.RepoGate = repoGateProjection(t.RepoGate)
	f.ActiveBlockers = t.ActiveBlockers
	f.BlockerWaits = t.readinessWaits
	if f.BlockerWaits == nil {
		for _, b := range t.ActiveBlockers {
			f.BlockerWaits = append(f.BlockerWaits, activeBlockerWait(b))
		}
	}
	f.RestoredAt, f.SomedayUntil = t.RestoredAt, t.SomedayUntil // the owner's marks on the hub (todo_marks.go)
	if t.Agents != nil {
		f.Agents = make([]projection.Agent, len(t.Agents))
	}
	for i, a := range t.Agents {
		f.Agents[i] = projection.Agent{MachineID: a.MachineID, SessionID: a.SessionID, LinkedAt: &a.LinkedAt, ReleasedAt: a.ReleasedAt,
			Title: a.Title, StartError: a.StartError, DismissedAt: a.DismissedAt}
		if c, ok := sessions[[2]string{a.MachineID, a.SessionID}]; ok && (a.ReleasedAt == nil || linked) && a.DismissedAt == nil {
			f.Sessions = append(f.Sessions, c)
		}
	}
	if v := t.Supervision; v != nil {
		f.Supervision = &projection.Supervision{State: v.State, Supervisor: v.Supervisor, PendingSince: v.PendingSince,
			FollowedUpAt: v.FollowedUpAt, UpdatedAt: v.UpdatedAt}
		if p := v.Parked; p != nil {
			parked := &projection.Parked{Reason: p.Reason, Until: p.Until, WaitingOn: p.WaitingOn}
			if p.Evidence != nil {
				ev := &projection.ParkEvidence{
					Kind:          p.Evidence.Kind,
					Target:        p.Evidence.Target,
					URL:           p.Evidence.URL,
					Wake:          p.Evidence.Wake,
					InteractionID: p.Evidence.InteractionID,
				}
				if c := p.Evidence.Contact; c != nil {
					ev.Contact = &assistantwire.TodoWaitContact{
						Channel: c.Channel,
						URL:     c.URL,
						Sender:  c.Sender,
						SentAt:  c.SentAt,
						Request: c.Request,
					}
				}
				parked.Evidence = ev
			}
			if h := p.Handoff; h != nil {
				parked.Handoff = &assistantwire.TodoHandoffRef{
					TodoID: wireids.TodoID(h.TodoID),
					Title:  h.Title,
					Check:  h.Check,
				}
			}
			f.Supervision.Parked = parked
		}
		if v.Reviews != nil {
			f.Supervision.Reviews = make([]projection.Review, len(v.Reviews))
		}
		for i, r := range v.Reviews {
			f.Supervision.Reviews[i] = projection.Review{At: r.At, Verdict: r.Verdict, By: r.By, Note: r.Note, Reason: r.Reason,
				Recommend: r.Recommend}
		}
		if v.Progress != nil {
			f.Supervision.Progress = &projection.Progress{At: v.Progress.At}
		}
	}
	if p := t.PRStatus; p != nil {
		f.PRStatus = &projection.PRStatus{URL: p.URL, Title: p.Title, State: p.State, Draft: p.Draft,
			Review: p.Review, Checks: p.Checks, Conflicts: p.Conflicts, CheckedAt: p.CheckedAt}
	}
	for _, p := range t.OtherPRs {
		f.OtherPRs = append(f.OtherPRs, projection.PRStatus{URL: p.URL, Title: p.Title, State: p.State, Draft: p.Draft,
			Review: p.Review, Checks: p.Checks, Conflicts: p.Conflicts, CheckedAt: p.CheckedAt})
	}
	if d := t.Delivery; d != nil {
		f.Delivery = &projection.Delivery{State: d.State, At: d.At, Owner: d.waitsForOwner(), Gate: d.Gate}
	}
	if a := t.Ask; a != nil {
		f.Ask = &projection.Ask{Outcome: a.Outcome, Verdict: a.Verdict, Recommend: a.Recommend, AskedAt: a.AskedAt,
			Risk: a.Risk, Question: a.Question, Deadline: a.Deadline, Default: a.Default, ForBriefing: a.ForBriefing}
		for _, o := range a.Options {
			f.Ask.Options = append(f.Ask.Options, assistantwire.OwnerAskOption{Label: o.Label, LeadsTo: o.LeadsTo})
		}
	}
	if r := t.DecisionReview; r != nil {
		f.DecisionReview = &projection.DecisionReview{ReviewAt: r.ReviewAt, DismissalID: r.DismissalID}
	}
	return f
}
