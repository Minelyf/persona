package acceptance

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/acceptfeedback"
	"github.com/nwverse/persona/server/internal/assistant/agentdelivery"
	"github.com/nwverse/persona/server/internal/assistant/task/taskapp/roundbind"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
	"pgregory.net/rapid"
)

// PutSettings writes all of values or, when one of them is refused, none.
func (f *fakeSettings) PutSettings(ctx context.Context, values map[string]any) error {
	for key := range values {
		if key == f.failPut {
			return errors.New("write refused")
		}
	}
	for key, value := range values {
		if err := f.PutSetting(ctx, key, value); err != nil {
			return err
		}
	}
	f.puts -= len(values) - 1 // one write
	return nil
}

type fakeHost struct{ st *fakeSettings }

func (h fakeHost) Settings() roundbind.RoundStore { return h.st }
func (fakeHost) WaitsChanged()                    {}
func (fakeHost) TaskSaved(db.TodoRow)             {}

func (f *fakeSettings) asks() *Book {
	return NewBook(fakeHost{f}, new(roundbind.Judging), func(string, ...any) {})
}

// stored are the rounds in the settings.
func (f *fakeSettings) stored(t *testing.T) map[string]*Ask {
	t.Helper()
	var out map[string]*Ask
	if _, err := f.Setting(t.Context(), acceptanceKey, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func noImages() error { return nil }

var needsYou = NewTask(nil, nil, "").Reviewed("needs_user", time.Time{}, false, false, false)

func decision(asked time.Time) Ask {
	return Ask{Conclusion: true, Outcome: OutcomeDecide, AskedAt: asked, Reason: "Which one?", Recommend: "A", Reversible: true,
		Deadline: asked.Add(time.Minute), Options: []assistantwire.TodoDecisionOption{{Label: "A"}, {Label: "B"}}}
}

func observed(asked time.Time) *agentdelivery.DecisionAnswerReceipt {
	row := db.TodoDecisionRow{ID: "dec", TodoID: "task", AskID: "ask", Choice: "A", CreatedAt: asked}
	return &agentdelivery.DecisionAnswerReceipt{Delivery: agentdelivery.Verifying, Choice: "A", Answer: "A", Observed: &row, DecisionAskedAt: asked}
}

// answers are the ways a round is answered, ended or followed up. Each says whether it took effect.
var answers = map[string]struct {
	round func(asked time.Time) Ask
	do    func(ctx context.Context, b *Book, asked time.Time) (bool, error)
}{
	"take": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, ok, err := b.Take(ctx, "task", asked, true, needsYou)
		return ok, err
	}},
	"end answered": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, err := b.EndAnswered(ctx, "task", asked, "", "B", "", nil)
		return err == nil, err
	}},
	"record answer": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, _, _, err := b.RecordAnswer(ctx, nil, asked, db.TodoDecisionRow{TodoID: "task", Choice: "B", CreatedAt: asked},
			&agentdelivery.DecisionAnswerReceipt{Delivery: "pending", Choice: "B", Answer: "B", DecisionAskedAt: asked}, noImages)
		return err == nil, err
	}},
	"intend": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		err := b.Intend(ctx, "task", asked, nil, observed(asked))
		return err == nil, err
	}},
	"delivered": {func(asked time.Time) Ask {
		a := decision(asked)
		a.AcceptedAt, a.Answer = asked, &agentdelivery.DecisionAnswerReceipt{Delivery: "pending", Choice: "B", DecisionAskedAt: asked}
		return a
	}, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, _, ok, err := b.Delivered(ctx, "task", asked, agentdelivery.DecisionAnswerReceipt{Delivery: "sent", Choice: "B", DecisionAskedAt: asked})
		return ok, err
	}},
	"words": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		ok, _, err := b.AnsweredInWords(ctx, "task", asked)
		return ok, err
	}},
	"words on a verification": {func(asked time.Time) Ask { return Ask{AskedAt: asked, Changed: "the page"} }, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		ok, _, err := b.AnsweredInWords(ctx, "task", asked)
		return ok, err
	}},
	"pass": {func(asked time.Time) Ask { return Ask{AskedAt: asked, Changed: "the page"} }, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, ok, err := b.Pass(ctx, "task", asked, NewTask(nil, nil, ""))
		return ok, err
	}},
	"feedback": {func(asked time.Time) Ask { return Ask{AskedAt: asked, Changed: "the page"} }, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		round, err := b.BeginFeedback(ctx, "task", asked, acceptfeedback.Round{Text: "Again"})
		return round != nil, err
	}},
	"deadline": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		return b.DeadlineHandled(ctx, "task", asked, time.Now(), needsYou)
	}},
	"handled in chat": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, ok, err := b.HandledInChat(ctx, "task", asked, DecisionAgentReply{At: asked.Add(time.Second), Handled: true})
		return ok, err
	}},
	"recheck": {decision, func(ctx context.Context, b *Book, asked time.Time) (bool, error) {
		_, ok, err := b.Recheck(ctx, "task", &Ask{AskedAt: asked}, time.Now(), time.Now())
		return ok, err
	}},
}

// An answer is for the round it names: once another one asks, whatever it is, the answer changes nothing of it, in
// memory or stored. For the round it names it is stored, and a restart reads it back.
func TestAnswersAreForTheirRound(t *testing.T) {
	for name, c := range answers {
		t.Run(name, func(t *testing.T) {
			ctx, st := t.Context(), &fakeSettings{}
			b, asked := st.asks(), time.Now().UTC().Add(-time.Hour)
			b.Keep(ctx, "task", c.round(asked), needsYou)
			before, _ := b.Ask("task")
			if ok, err := c.do(ctx, b, asked.Add(-time.Minute)); ok || err != nil && !errors.Is(err, ErrRoundOver) && !errors.Is(err, errFeedbackRoundChanged) {
				t.Fatalf("an answer to a round that was replaced took: %v %v", ok, err)
			}
			if after, _ := b.Ask("task"); !reflect.DeepEqual(before, after) {
				t.Fatalf("it changed the round that asks now:\n%+v\n%+v", before, after)
			}
			if ok, err := c.do(ctx, b, asked); !ok || err != nil {
				t.Fatalf("the answer to the round that asks: %v %v", ok, err)
			}
			after, stands := b.Ask("task")
			if reflect.DeepEqual(before, after) {
				t.Fatal("the answer left no trace")
			}
			again, ok := st.asks().Ask("task")
			if ok != stands || !again.AcceptedAt.Equal(after.AcceptedAt) || !again.DueAt.Equal(after.DueAt) || (again.Answer == nil) != (after.Answer == nil) {
				t.Fatalf("after a restart: %+v, want %+v", again, after)
			}
		})
	}
}

// What cannot be saved did not happen: the round is as it was, for the next try and in what is saved for others.
func TestAFailedSavePutsTheRoundBack(t *testing.T) {
	for name, c := range answers {
		t.Run(name, func(t *testing.T) {
			ctx, st := t.Context(), &fakeSettings{}
			b, asked := st.asks(), time.Now().UTC().Add(-time.Hour)
			b.Keep(ctx, "task", c.round(asked), needsYou)
			before, _ := b.Ask("task")
			st.failPut = acceptanceKey
			if ok, err := c.do(ctx, b, asked); ok || err == nil {
				t.Fatalf("an answer that could not be saved took: %v %v", ok, err)
			}
			if after, _ := b.Ask("task"); !reflect.DeepEqual(before, after) {
				t.Fatalf("the round is not as it was:\n%+v\n%+v", before, after)
			}
			st.failPut = ""
			b.Keep(ctx, "other", decision(asked), needsYou) // saves the whole book
			if saved := st.stored(t)["task"]; saved == nil || !saved.AcceptedAt.Equal(before.AcceptedAt) || !saved.DueAt.Equal(before.DueAt) || saved.Feedback != nil {
				t.Fatalf("another round's save stored the answer that failed: %+v", saved)
			}
			if ok, err := c.do(ctx, b, asked); !ok || err != nil {
				t.Fatalf("the same answer once the store is back: %v %v", ok, err)
			}
		})
	}
}

// An answer whose images could not be stored has not ended the round: nobody is told of words without their pictures.
func TestAnAnswerWaitsForItsImages(t *testing.T) {
	ctx, b, asked := t.Context(), (&fakeSettings{}).asks(), time.Now().UTC().Add(-time.Hour)
	b.Keep(ctx, "task", decision(asked), needsYou)
	_, _, _, err := b.RecordAnswer(ctx, nil, asked, db.TodoDecisionRow{TodoID: "task", Choice: "B", CreatedAt: time.Now().UTC()},
		&agentdelivery.DecisionAnswerReceipt{Delivery: "pending", Choice: "B", DecisionAskedAt: asked}, func() error { return errors.New("no room") })
	if a, _ := b.Ask("task"); !errors.Is(err, ErrStore) || !a.AcceptedAt.IsZero() || a.Answer != nil {
		t.Fatalf("answered without its images: %v %+v", err, a)
	}
}

// A decision asked anew while its recommendation is on its way is not ended by it.
func TestARecommendationUnderWayLeavesANewerRoundOpen(t *testing.T) {
	ctx, b, asked := t.Context(), (&fakeSettings{}).asks(), time.Now().UTC().Add(-time.Hour)
	b.Keep(ctx, "task", decision(asked), needsYou)
	if _, ok, err := b.Take(ctx, "task", asked, false, needsYou); !ok || err != nil {
		t.Fatal(ok, err)
	}
	newer := asked.Add(time.Minute)
	if _, _, ok := b.ClaimConclusion(ctx, "task", needsYou, true, newer); !ok {
		t.Fatal("the newer decision was not claimed")
	}
	b.Keep(ctx, "task", decision(newer), needsYou)
	if _, ok := b.Taken(ctx, "task", asked, false); ok {
		t.Fatal("the answer to the older round was kept")
	}
	if b.AnsweredElsewhere(ctx, "task", asked) {
		t.Fatal("the answer to the older round took the newer one's default away")
	}
	if a, ok := b.Ask("task"); !ok || !a.AskedAt.Equal(newer) || !a.AcceptedAt.IsZero() || !a.DueAt.IsZero() {
		t.Fatalf("the newer round: %+v", a)
	}
}

type opening struct {
	overlap time.Duration // how long Open waits for another Open to come in beside it
	opened  atomic.Int32
	removed atomic.Int32
}

func (o *opening) Open(context.Context) (OutsideDecision, error) {
	n := o.opened.Add(1)
	for end := time.Now().Add(o.overlap); o.opened.Load() == 1 && time.Now().Before(end); {
		runtime.Gosched()
	}
	task := OutsideTaskPrefix + string(rune('a'+n))
	a := decision(time.Now().UTC().Add(-time.Hour))
	a.OutsideID, a.NoCard = "odc"+task, true
	return OutsideDecision{ID: a.OutsideID, Caller: "script", Ref: "release", Fingerprint: "f", AskTodoID: task, Ask: a}, nil
}

func (o *opening) Remove(context.Context, *OutsideDecision) { o.removed.Add(1) }

// The caller's record, its round and the answers of ended rounds are one write: all of it is stored or none.
func TestOutsideDecisionIsSavedWithItsRound(t *testing.T) {
	ctx, st, o := t.Context(), &fakeSettings{failPut: outsideDecisionsKey}, new(opening)
	b := st.asks()
	if _, raised, err := b.RaiseOutside(ctx, "script", "release", "f", o); raised || !errors.Is(err, ErrOutsideStore) || o.removed.Load() != 1 {
		t.Fatalf("unsaved: %v %v, to-dos removed %d", raised, err, o.removed.Load())
	}
	if len(st.stored(t)) != 0 || b.OutsideWaits(OutsideTaskPrefix+"b") {
		t.Fatalf("half a decision was kept: %v", st.stored(t))
	}
	st.failPut = ""
	b.Keep(ctx, "task", decision(time.Now().UTC().Add(-time.Hour)), needsYou)
	asked := st.stored(t)["task"].AskedAt
	if _, _, _, err := b.RecordAnswer(ctx, nil, asked, db.TodoDecisionRow{TodoID: "task", Choice: "A", CreatedAt: time.Now().UTC()},
		&agentdelivery.DecisionAnswerReceipt{Delivery: "pending", Choice: "A", DecisionAskedAt: asked, UpdatedAt: time.Now()}, noImages); err != nil {
		t.Fatal(err)
	}
	newer := NewTask(nil, new(asked.Add(time.Second)), "").Reviewed("needs_user", time.Time{}, false, false, false)
	if _, _, ok := b.ClaimConclusion(ctx, "task", newer, true, time.Now().UTC()); !ok {
		t.Fatal("the next decision was not claimed")
	}
	puts := st.puts
	rec, raised, err := b.RaiseOutside(ctx, "script", "release", "f", o)
	if err != nil || !raised || st.puts != puts+1 {
		t.Fatalf("raised %v %v in %d writes", raised, err, st.puts-puts)
	}
	if left := st.stored(t)["task"]; left == nil || len(left.Unsettled) != 1 {
		t.Fatalf("the answer of the replaced round was not saved with it: %+v", left)
	}
	if _, waits, ok, err := b.AnswerOutside(ctx, rec.AskTodoID, rec.Ask.AskedAt, assistantwire.OutsideDecisionAnswer{Option: "B"}, false); !ok || err != nil || waits.Ref != "release" {
		t.Fatalf("answer: %v %v %+v", ok, err, waits)
	}
	again, err := st.asks().OutsideFor(ctx, "script", rec.ID)
	if err != nil || again.Ask.OutsideAnswer == nil || again.Ask.OutsideAnswer.Option != "B" || st.stored(t)[rec.AskTodoID].AcceptedAt.IsZero() {
		t.Fatalf("after a restart: %+v %v", again, err)
	}
}

func TestOneRaiseForARef(t *testing.T) {
	b, o := (&fakeSettings{}).asks(), &opening{overlap: 100 * time.Millisecond}
	var raised atomic.Int32
	ids := make(chan string, 8)
	var wg sync.WaitGroup
	for range cap(ids) {
		wg.Go(func() {
			rec, is, err := b.RaiseOutside(context.Background(), "script", "release", "f", o)
			if err != nil {
				t.Error(err)
			}
			if is {
				raised.Add(1)
			}
			ids <- rec.ID
		})
	}
	wg.Wait()
	first := <-ids
	for len(ids) > 0 {
		if id := <-ids; id != first {
			t.Fatalf("the same ref raised %s and %s", first, id)
		}
	}
	if raised.Load() != 1 || o.opened.Load() != 1 {
		t.Fatalf("raised %d, to-dos opened %d", raised.Load(), o.opened.Load())
	}
	if _, _, err := b.RaiseOutside(t.Context(), "script", "release", "other", o); !errors.Is(err, ErrOutsideRef) {
		t.Fatalf("another decision under the same ref: %v", err)
	}
}

// Of the owner's answer and the caller's withdrawal one takes effect, and both sides hear of the same one.
func TestAnswerAndWithdrawalExcludeEachOther(t *testing.T) {
	for range 50 {
		ctx, b := t.Context(), (&fakeSettings{}).asks()
		rec, _, err := b.RaiseOutside(ctx, "script", "release", "f", new(opening))
		if err != nil {
			t.Fatal(err)
		}
		var answered, withdrawn bool
		var wg sync.WaitGroup
		wg.Go(func() {
			defer b.turns.Begin(rec.AskTodoID).End()
			_, _, answered, _ = b.AnswerOutside(ctx, rec.AskTodoID, rec.Ask.AskedAt, assistantwire.OutsideDecisionAnswer{Option: "A"}, false)
		})
		wg.Go(func() { _, withdrawn, _ = b.WithdrawOutside(ctx, "script", rec.ID) })
		wg.Wait()
		got, err := b.OutsideFor(ctx, "script", rec.ID)
		if err != nil || answered == withdrawn || answered != (got.Ask.OutsideAnswer != nil) || withdrawn != !got.Ask.WithdrawnAt.IsZero() {
			t.Fatalf("answered %v, withdrawn %v, the caller reads %+v (%v)", answered, withdrawn, got.Ask, err)
		}
	}
}

// While an answer is on its way, which its task's turn covers, the caller's withdrawal waits.
func TestWithdrawalWaitsForTheTurn(t *testing.T) {
	b := (&fakeSettings{}).asks()
	rec, _, err := b.RaiseOutside(t.Context(), "script", "release", "f", new(opening))
	if err != nil {
		t.Fatal(err)
	}
	answering, done := b.turns.Begin(rec.AskTodoID), make(chan error)
	go func() { _, _, err := b.WithdrawOutside(context.Background(), "script", rec.ID); done <- err }()
	for waiting := 1; waiting < 2; runtime.Gosched() {
		select {
		case err := <-done:
			t.Fatalf("withdrawn during the answer: %v", err)
		default:
		}
		b.turns.mu.Lock()
		waiting = b.turns.byTask[rec.AskTodoID].n
		b.turns.mu.Unlock()
	}
	if _, _, ok, err := b.AnswerOutside(t.Context(), rec.AskTodoID, rec.Ask.AskedAt, assistantwire.OutsideDecisionAnswer{Option: "A"}, false); !ok || err != nil {
		t.Fatalf("the answer under way: %v %v", ok, err)
	}
	answering.End()
	if err := <-done; !errors.Is(err, ErrOutsideClosed) {
		t.Fatalf("the withdrawal after the answer: %v", err)
	}
}

// The owner's close withdraws the decision only when the close is written, and gives it back when it is undone.
func TestAnUndoneCloseLeavesTheDecisionWaiting(t *testing.T) {
	ctx, st := t.Context(), &fakeSettings{}
	b := st.asks()
	rec, _, err := b.RaiseOutside(ctx, "script", "release", "f", new(opening))
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.CloseOutside(ctx, rec.AskTodoID)
	if err != nil || !c.Pending() || !b.OutsideWaits(rec.AskTodoID) {
		t.Fatalf("begun: %v, pending %v", err, c.Pending())
	}
	if _, ok := b.turns.TryBegin(rec.AskTodoID); ok {
		t.Fatal("an answer could go ahead during the close")
	}
	st.failPut = outsideDecisionsKey
	if err := c.Withdraw(ctx); !errors.Is(err, ErrOutsideStore) || !b.OutsideWaits(rec.AskTodoID) {
		t.Fatalf("an unsaved withdrawal: %v, waits %v", err, b.OutsideWaits(rec.AskTodoID))
	}
	st.failPut = ""
	if err := c.Withdraw(ctx); err != nil || b.OutsideWaits(rec.AskTodoID) {
		t.Fatalf("withdrawn: %v", err)
	}
	c.Undo(ctx)
	if _, told := c.Withdrawn(); told || !b.OutsideWaits(rec.AskTodoID) || !st.asks().OutsideWaits(rec.AskTodoID) {
		t.Fatal("the undone close still counts as a withdrawal")
	}
	c.End()
	c.End()
	turn, ok := b.turns.TryBegin(rec.AskTodoID)
	if !ok {
		t.Fatal("the close kept its turn")
	}
	turn.End()
	if none, err := b.CloseOutside(ctx, "task"); err != nil || none.Pending() || none.Withdraw(ctx) != nil {
		t.Fatalf("a to-do that shows none: %v", err)
	}
}

// A restart finds the complete ask behind a claim, never the empty claim, and nothing is written over an unread book.
func TestRestartKeepsThePreparedAsk(t *testing.T) {
	ctx, st, asked := t.Context(), &fakeSettings{}, time.Now().UTC()
	b := st.asks()
	if _, _, ok := b.ClaimConclusion(ctx, "task", needsYou, true, asked); !ok {
		t.Fatal("not claimed")
	}
	b.Keep(ctx, "other", decision(asked), needsYou)
	if a, ok := st.asks().Ask("task"); ok {
		t.Fatalf("an empty claim was read back: %+v", a)
	}
	if _, ok, err := b.Prepare(ctx, "task", decision(asked), needsYou); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, ok := b.Ask("task"); ok {
		t.Fatal("a claim is listed as asked")
	}
	if a, ok := st.asks().Ask("task"); !ok || a.Reason != "Which one?" {
		t.Fatalf("the ask behind the claim was lost: %+v", a)
	}
	raw := string(st.rows[acceptanceKey])
	st.failGet = acceptanceKey
	unread := st.asks()
	unread.Briefed(ctx, map[string]time.Time{"task": asked}, true)
	unread.Keep(ctx, "third", decision(asked), needsYou)
	if _, readable, _ := unread.Read("task"); readable || string(st.rows[acceptanceKey]) != raw {
		t.Fatal("a book that could not be read was written")
	}
}

// Copies the book gives out are the caller's own.
func TestACopyDoesNotReachTheBook(t *testing.T) {
	ctx, b, asked := t.Context(), (&fakeSettings{}).asks(), time.Now().UTC()
	given := decision(asked)
	given.AgentReply = &DecisionAgentReply{Text: "Later"}
	b.Keep(ctx, "task", given, needsYou)
	want, _ := json.Marshal(given)
	given.Options[0].Label, given.AgentReply.Text = "changed", "changed"
	a, _ := b.Ask("task")
	a.Options[0].Label, a.AgentReply.Text = "changed", "changed"
	if now, _ := b.Ask("task"); !jsonEqual(now, want) {
		t.Fatalf("the round changed through a copy: %+v", now)
	}
}

func jsonEqual(a Ask, want []byte) bool {
	got, _ := json.Marshal(a)
	return string(got) == string(want)
}

func TestSupersedeClearsBlockedDecisionAndBlockedWaitsHonorsSupervisionProgress(t *testing.T) {
	ctx, st := t.Context(), &fakeSettings{}
	b := st.asks()
	asked := time.Date(2026, 12, 29, 5, 8, 0, 0, time.UTC)
	answered := asked.Add(12 * time.Minute)
	laterReview := asked.Add(30 * time.Minute)

	b.Keep(ctx, "task", decision(asked), needsYou)
	if _, _, _, err := b.RecordAnswer(ctx, nil, asked, db.TodoDecisionRow{
		TodoID: "task", Choice: "B", CreatedAt: answered,
	}, &agentdelivery.DecisionAnswerReceipt{
		Delivery: "pending", Choice: "B", Answer: "B", DecisionAskedAt: asked,
	}, noImages); err != nil {
		t.Fatalf("RecordAnswer: %v", err)
	}
	blocked, _, ok, err := b.Delivered(ctx, "task", asked, agentdelivery.DecisionAnswerReceipt{
		Delivery: "blocked", Choice: "B", Answer: "B", DecisionAskedAt: asked, LastError: "dialog open",
	})
	if err != nil || !ok || !blocked.Blocked() {
		t.Fatalf("Delivered(blocked): ok=%v err=%v ask=%+v", ok, err, blocked)
	}

	// Blocked decision still waits while the task is open after userDecided cleared needs_user with no later review.
	afterAnswer := NewTask(nil, nil, "").Reviewed("", asked, false, false, false)
	if !blocked.BlockedWaits(afterAnswer) {
		t.Fatal("BlockedWaits = false right after userDecided; want true while waiting for owner retry/hand-off")
	}

	// Once supervision moves to user_check, accepted, cancelled, closed, reopened, or a newer review, it stops waiting.
	doneAt := laterReview
	for _, tc := range []struct {
		name string
		task Task
	}{
		{"user_check", NewTask(nil, nil, "").Reviewed("user_check", time.Time{}, false, false, true)},
		{"accepted", NewTask(nil, nil, "").Reviewed("accepted", time.Time{}, false, false, false)},
		{"cancelled", NewTask(nil, nil, "").Reviewed("cancelled", laterReview, false, false, false)},
		{"closed", NewTask(&doneAt, nil, db.DoneByReview).Reviewed("", asked, false, false, false)},
		{"reopened", NewTask(nil, &laterReview, "").Reviewed("", asked, false, false, false)},
		{"later_rework_review", NewTask(nil, nil, "").Reviewed("rework", laterReview, false, false, false)},
	} {
		if blocked.BlockedWaits(tc.task) {
			t.Fatalf("BlockedWaits(%s) = true; want false once supervision moved on", tc.name)
		}
	}

	// Supersede must retire a blocked decision too, clearing Delivery="blocked" while preserving AcceptedAt.
	ended, superseded := b.Supersede(ctx, "task", "accepted for user verification")
	if !superseded {
		t.Fatal("Supersede on blocked decision returned ok=false; want true")
	}
	if ended.Blocked() || ended.Answer == nil || ended.Answer.Delivery != "none" || !ended.Superseded || !ended.AcceptedAt.Equal(answered) {
		t.Fatalf("superseded blocked ask = %+v, answer = %+v", ended, ended.Answer)
	}
	if _, again := b.Supersede(ctx, "task", "repeat"); again {
		t.Fatal("second Supersede should be a no-op")
	}

	// Persisted reload agrees and allows ClaimVerification for user_check.
	reloaded := st.asks()
	stored, found := reloaded.Ask("task")
	if !found || stored.Blocked() || !stored.Superseded {
		t.Fatalf("reloaded ask = found:%v %+v", found, stored)
	}
	userCheckTask := NewTask(nil, nil, "").Reviewed("user_check", time.Time{}, false, false, true)
	if _, claimed := reloaded.ClaimVerification(ctx, "task", userCheckTask, true); !claimed {
		t.Fatal("ClaimVerification(user_check) refused after Supersede of blocked decision")
	}
}

func TestRapidBlockedWaitsAndSupersede(t *testing.T) {
	base := time.Date(2026, 12, 29, 5, 8, 0, 0, time.UTC)
	rapid.Check(t, func(rt *rapid.T) {
		delivery := rapid.SampledFrom([]string{"", "none", "pending", "delivered", "blocked"}).Draw(rt, "delivery")
		state := rapid.SampledFrom([]string{"", "needs_user", "rework", "user_check", "accepted", "cancelled"}).Draw(rt, "state")
		closed := rapid.Bool().Draw(rt, "closed")
		reopenDelta := rapid.IntRange(-60, 60).Draw(rt, "reopenDelta")
		hasReopen := rapid.Bool().Draw(rt, "hasReopen")
		refuseDelta := rapid.IntRange(-60, 60).Draw(rt, "refuseDelta")
		hasRefuse := rapid.Bool().Draw(rt, "hasRefuse")

		asked := base
		ask := decision(asked)
		if delivery != "" {
			ask.AcceptedAt = asked.Add(time.Minute)
			ask.Answer = &agentdelivery.DecisionAnswerReceipt{
				Delivery:        delivery,
				Choice:          "A",
				Answer:          "A",
				DecisionAskedAt: asked,
			}
		}

		var doneAt, reopenedAt *time.Time
		if closed {
			d := asked.Add(10 * time.Minute)
			doneAt = &d
		}
		if hasReopen {
			r := asked.Add(time.Duration(reopenDelta) * time.Second)
			reopenedAt = &r
		}
		var refusedAt time.Time
		if hasRefuse {
			refusedAt = asked.Add(time.Duration(refuseDelta) * time.Second)
		}
		task := NewTask(doneAt, reopenedAt, "").Reviewed(state, refusedAt, false, false, state == "user_check")

		got := ask.BlockedWaits(task)
		if delivery != "blocked" && got {
			rt.Fatalf("non-blocked delivery %q returned BlockedWaits=true", delivery)
		}
		if (closed || state == "user_check" || state == "accepted" || state == "cancelled") && got {
			rt.Fatalf("terminal/user_check task (closed=%v state=%q) returned BlockedWaits=true", closed, state)
		}
		if hasReopen && reopenedAt.After(asked) && got {
			rt.Fatalf("reopened task after askedAt returned BlockedWaits=true")
		}
		if hasRefuse && refusedAt.After(asked) && got {
			rt.Fatalf("later refusedAt after askedAt returned BlockedWaits=true")
		}

		// Supersede on any open or blocked decision always clears BlockedWaits and is idempotent.
		st := &fakeSettings{}
		b := st.asks()
		b.Keep(context.Background(), "task", ask, needsYou)
		ended, ok := b.Supersede(context.Background(), "task", "moved on")
		wantSupersede := ask.AcceptedAt.IsZero() || delivery == "blocked"
		if ok != wantSupersede {
			rt.Fatalf("Supersede ok=%v, want %v (delivery=%q)", ok, wantSupersede, delivery)
		}
		if ok {
			if ended.Blocked() || ended.BlockedWaits(task) || !ended.Superseded {
				rt.Fatalf("superseded ask still blocked or not superseded: %+v", ended)
			}
			if _, again := b.Supersede(context.Background(), "task", "repeat"); again {
				rt.Fatalf("second Supersede succeeded, want idempotent false")
			}
		}
	})
}

func TestBlockedContinuationAndReplayGuard(t *testing.T) {
	base := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	asked := base.Add(time.Minute)
	answered := base.Add(2 * time.Minute)
	relBefore := base.Add(90 * time.Second)
	relAfter := base.Add(3 * time.Minute)
	contAt := base.Add(4 * time.Minute)
	errStale := errors.New("stale")
	errReleased := errors.New("released")

	mkBlocked := func(probeMid, probeSid, linkSid string, probeLinkedAt, tempLinkedAt time.Time, prior ...assistantwire.SessionRef) Ask {
		a := decision(asked)
		a.MachineID, a.SessionID = probeMid, cmp.Or(linkSid, probeSid)
		a.AcceptedAt = answered
		a.PriorAgents = prior
		a.PriorAgentsKnown = true
		a.Answer = &agentdelivery.DecisionAnswerReceipt{
			Delivery:          "blocked",
			Choice:            "A",
			Answer:            "A",
			DecisionAskedAt:   asked,
			ProbeMachine:      probeMid,
			ProbeSession:      probeSid,
			ProbeLinkSession:  linkSid,
			ProbeLinkedAt:     probeLinkedAt,
			TemporaryLinkedAt: tempLinkedAt,
		}
		return a
	}

	a := mkBlocked("box", "s1", "", time.Time{}, time.Time{})
	for _, tc := range []struct {
		name         string
		ask          Ask
		agents       []AgentLink
		incomplete   bool
		wantWaits    bool
		wantReleased bool
		wantErr      error
	}{
		{"active_target_retryable", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base}}, false, true, false, nil},
		{"active_target_with_new_helper_still_waits", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, true, false, nil},
		{"prior_helper_refreshed_does_not_clear", mkBlocked("box", "s1", "", time.Time{}, time.Time{}, assistantwire.SessionRef{MachineID: "box", SessionID: "s1"}, assistantwire.SessionRef{MachineID: "box", SessionID: "h1"}), []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "h1", linkedAt: contAt}}, false, true, true, errReleased},
		{"prior_agents_still_allows_new_continuation", mkBlocked("box", "s1", "", time.Time{}, time.Time{}, assistantwire.SessionRef{MachineID: "box", SessionID: "s1"}, assistantwire.SessionRef{MachineID: "box", SessionID: "h1"}), []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "h1", linkedAt: contAt}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, false, true, errStale},
		{"alias_target_recorded_link_active_with_helper_stays_open", mkBlocked("box", "current", "old", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "old", linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, false, true, false, nil},
		{"alias_target_recorded_link_released_and_continuation_clears", mkBlocked("box", "current", "old", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "old", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, false, true, errStale},
		{"alias_target_preupgrade_unique_alias_active_with_helper_stays_open", mkBlocked("box", "current", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "old", aliases: []string{"current"}, linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, false, true, false, nil},
		{"alias_target_preanswer_released_exact_does_not_shadow_active_alias", mkBlocked("box", "current", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "current", linkedAt: base, releasedAt: &relBefore}, {machineID: "box", sessionID: "old", aliases: []string{"current"}, linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, false, true, false, nil},
		{"alias_target_postanswer_released_exact_beats_alias", mkBlocked("box", "current", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "current", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "old", aliases: []string{"current"}, linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, false, false, true, errStale},
		{"alias_target_ambiguous_aliases_hold_card_and_block_resend", mkBlocked("box", "current", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "old1", aliases: []string{"current"}, linkedAt: base}, {machineID: "box", sessionID: "old2", aliases: []string{"current"}, linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, false, true, false, errReleased},
		{"alias_target_incomplete_listing_holds_card_and_blocks_resend", mkBlocked("box", "current", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "current", linkedAt: base, releasedAt: &relBefore}, {machineID: "box", sessionID: "old", linkedAt: base}, {machineID: "box", sessionID: "helper", linkedAt: contAt}}, true, true, false, errReleased},
		{"released_after_answer_no_continuation", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}}, false, true, true, errReleased},
		{"hard_unlinked_explicit_target_guards_resend", a, []AgentLink{{machineID: "box", sessionID: "h1", linkedAt: base}}, false, true, true, errReleased},
		{"released_before_answer_no_continuation_resumable", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relBefore}}, false, true, false, nil},
		{"released_and_continuation_clears", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, false, true, errStale},
		{"released_before_answer_then_continuation_clears", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relBefore}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, false, false, errStale},
		{"failed_start_continuation_does_not_clear", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "s2", linkedAt: contAt, startError: "spawn failed"}}, false, true, true, errReleased},
		{"rolled_back_continuation_does_not_clear", a, []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "s2", linkedAt: contAt, releasedAt: &contAt}}, false, true, true, errReleased},
		{"agy_same_pane_new_generation_clears_even_in_prior_agents", mkBlocked("box", "agy-w1-p1", "", base, time.Time{}, assistantwire.SessionRef{MachineID: "box", SessionID: "agy-w1-p1"}), []AgentLink{{machineID: "box", sessionID: "agy-w1-p1", linkedAt: contAt}}, false, false, true, errStale},
		{"agy_temporary_relink_stays_active", mkBlocked("box", "agy-w1-p1", "", base, contAt), []AgentLink{{machineID: "box", sessionID: "agy-w1-p1", linkedAt: contAt}}, false, true, false, nil},
		{"unrecorded_target_all_pre_answer_released_plus_continuation", mkBlocked("", "", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, false, true, errStale},
		{"unrecorded_target_pre_answer_active_stays_open", mkBlocked("", "", "", time.Time{}, time.Time{}), []AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base}, {machineID: "box", sessionID: "s2", linkedAt: contAt}}, false, true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := NewTask(nil, nil, "").WithAgents(tc.agents)
			if tc.incomplete {
				task = task.WithSessionAliases("box", nil, false)
			}
			if got := tc.ask.BlockedWaits(task); got != tc.wantWaits {
				t.Fatalf("BlockedWaits = %v, want %v", got, tc.wantWaits)
			}
			if got := tc.ask.BlockedTargetReleased(task); got != tc.wantReleased {
				t.Fatalf("BlockedTargetReleased = %v, want %v", got, tc.wantReleased)
			}
			if got := tc.ask.BlockedReplayErr(task, true, errStale, errReleased); got != tc.wantErr {
				t.Fatalf("BlockedReplayErr = %v, want %v", got, tc.wantErr)
			}
			if got, want := tc.ask.BlockedGuard(task), tc.wantErr == nil; got != want {
				t.Fatalf("BlockedGuard = %v, want %v", got, want)
			}
		})
	}

	// Real WithSessionAliases: two live sessions both claiming active member "old" must mark uncertainty,
	// holding the blocked card open and refusing Resend (never 409 ask_stale).
	t.Run("with_session_aliases_multi_session_claim_holds_card_and_blocks_resend", func(t *testing.T) {
		sCur := proto.Session{MachineID: "box", SessionID: "current"}
		sCur.SetAliases([]string{"old"})
		sOther := proto.Session{MachineID: "box", SessionID: "another"}
		sOther.SetAliases([]string{"old"})
		ask := mkBlocked("box", "current", "", time.Time{}, time.Time{})
		task := NewTask(nil, nil, "").WithAgents([]AgentLink{
			{machineID: "box", sessionID: "old", linkedAt: base},
			{machineID: "box", sessionID: "helper", linkedAt: contAt},
		}).WithSessionAliases("box", []proto.Session{sCur, sOther}, true)
		if !ask.BlockedWaits(task) || ask.BlockedTargetReleased(task) || ask.BlockedReplayErr(task, true, errStale, errReleased) != errReleased || ask.BlockedGuard(task) {
			t.Fatalf("ambiguous inventory was not fail-safe: waits=%v released=%v err=%v guard=%v",
				ask.BlockedWaits(task), ask.BlockedTargetReleased(task), ask.BlockedReplayErr(task, true, errStale, errReleased), ask.BlockedGuard(task))
		}
	})

	// Mixed-alias counterexample: current claims [old, helper] while another also claims [old].
	// Even though helper uniquely matches current, old's inventory ambiguity must propagate to
	// targetUncertain BEFORE accepting activeCount == 1, holding the card and blocking Resend.
	t.Run("with_session_aliases_mixed_ambiguous_and_other_match_holds_card_and_blocks_resend", func(t *testing.T) {
		sCur := proto.Session{MachineID: "box", SessionID: "current"}
		sCur.SetAliases([]string{"old", "helper"})
		sOther := proto.Session{MachineID: "box", SessionID: "another"}
		sOther.SetAliases([]string{"old"})
		ask := mkBlocked("box", "current", "", time.Time{}, time.Time{})
		task := NewTask(nil, nil, "").WithAgents([]AgentLink{
			{machineID: "box", sessionID: "old", linkedAt: base},
			{machineID: "box", sessionID: "helper", linkedAt: base},
		}).WithSessionAliases("box", []proto.Session{sCur, sOther}, true)
		if !ask.BlockedWaits(task) || ask.BlockedTargetReleased(task) || ask.BlockedReplayErr(task, true, errStale, errReleased) != errReleased || ask.BlockedGuard(task) {
			t.Fatalf("mixed ambiguous alias allowed resend or cleared card: waits=%v released=%v err=%v guard=%v",
				ask.BlockedWaits(task), ask.BlockedTargetReleased(task), ask.BlockedReplayErr(task, true, errStale, errReleased), ask.BlockedGuard(task))
		}
	})

	// Hot-path: WithLiveAliases skips inventory lookup when an exact active or post-answer-released
	// member already exists, and CacheSessionAliases invokes list once per machine across multiple asks.
	t.Run("with_live_aliases_skips_direct_match_and_caches_per_machine", func(t *testing.T) {
		calls := 0
		sCur := proto.Session{MachineID: "box", SessionID: "current"}
		sCur.SetAliases([]string{"old"})
		list := CacheSessionAliases(func(m string) ([]proto.Session, bool) {
			calls++
			return []proto.Session{sCur}, true
		})
		directTask := NewTask(nil, nil, "").WithAgents([]AgentLink{{machineID: "box", sessionID: "s1", linkedAt: base}})
		_ = WithLiveAliases(directTask, &a, list)
		if calls != 0 {
			t.Fatalf("direct exact-ID match triggered %d alias list calls, want 0", calls)
		}
		aliasAsk := mkBlocked("box", "current", "", time.Time{}, time.Time{})
		aliasTask := NewTask(nil, nil, "").WithAgents([]AgentLink{{machineID: "box", sessionID: "old", linkedAt: base}})
		for range 10 {
			got := WithLiveAliases(aliasTask, &aliasAsk, list)
			if !aliasAsk.BlockedWaits(got) {
				t.Fatal("expected aliased active target to wait")
			}
		}
		if calls != 1 {
			t.Fatalf("CacheSessionAliases called list %d times for 10 same-machine alias asks, want 1", calls)
		}
	})

	// Real legacy baseline JSON (no probe_link_session, no prior_agents, no prior_agents_known) must
	// conservatively keep the blocked card open when A is released and historical helper H is refreshed.
	t.Run("legacy_json_without_prior_agents_known_keeps_card_open", func(t *testing.T) {
		raw := []byte(`{"conclusion":true,"outcome":"decide","machine_id":"box","session_id":"s1","asked_at":"2026-12-30T10:01:00Z","accepted_at":"2026-12-30T10:02:00Z","chosen":"A","answer_receipt":{"delivery":"blocked","choice":"A","answer":"A","decision_asked_at":"2026-12-30T10:01:00Z","probe_machine":"box","probe_session":"s1"}}`)
		var legacy Ask
		if err := json.Unmarshal(raw, &legacy); err != nil {
			t.Fatalf("unmarshal legacy ask: %v", err)
		}
		if legacy.PriorAgentsKnown || len(legacy.PriorAgents) != 0 {
			t.Fatalf("unexpected prior snapshot on legacy ask: known=%v prior=%+v", legacy.PriorAgentsKnown, legacy.PriorAgents)
		}
		task := NewTask(nil, nil, "").WithAgents([]AgentLink{
			{machineID: "box", sessionID: "s1", linkedAt: base, releasedAt: &relAfter},
			{machineID: "box", sessionID: "h1", linkedAt: contAt},
		})
		if !legacy.BlockedWaits(task) || !legacy.BlockedTargetReleased(task) || legacy.BlockedReplayErr(task, true, errStale, errReleased) != errReleased {
			t.Fatalf("legacy ask without prior snapshot cleared prematurely: waits=%v released=%v err=%v",
				legacy.BlockedWaits(task), legacy.BlockedTargetReleased(task), legacy.BlockedReplayErr(task, true, errStale, errReleased))
		}
	})
}

func TestRapidBlockedContinuationAndReplayGuard(t *testing.T) {
	base := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	asked := base.Add(time.Minute)
	answered := base.Add(2 * time.Minute)
	errStale, errReleased, errCompleted := errors.New("stale"), errors.New("released"), errors.New("completed")

	rapid.Check(t, func(rt *rapid.T) {
		explicitTarget := rapid.Bool().Draw(rt, "explicitTarget")
		boundAGY := explicitTarget && rapid.Bool().Draw(rt, "boundAGY")
		aliased := explicitTarget && !boundAGY && rapid.Bool().Draw(rt, "aliased")
		recordedLink := aliased && rapid.Bool().Draw(rt, "recordedLink")
		tempRelink := boundAGY && rapid.Bool().Draw(rt, "tempRelink")

		targetMid, targetSid, probeSid, linkSid := "", "", "", ""
		var probeLinkedAt, tempLinkedAt time.Time
		if explicitTarget {
			targetMid = "box"
			targetSid, probeSid = "s1", "s1"
			if boundAGY {
				targetSid, probeSid = "agy-w1-p1", "agy-w1-p1"
				probeLinkedAt = base
			} else if aliased {
				probeSid = "current"
				if recordedLink {
					linkSid = "s1"
				}
			}
		}

		n := rapid.IntRange(0, 4).Draw(rt, "agentCount")
		agents := make([]AgentLink, 0, n)
		for i := range n {
			sid := rapid.SampledFrom([]string{"s1", "s2", "s3", "agy-w1-p1"}).Draw(rt, "sid")
			delta := rapid.IntRange(-120, 300).Draw(rt, "linkedDeltaSec")
			linkedAt := answered.Add(time.Duration(delta) * time.Second)
			if i == 0 && boundAGY && sid == targetSid && rapid.Bool().Draw(rt, "matchGen") {
				linkedAt = base
			}
			var relAt, disAt *time.Time
			if rapid.Bool().Draw(rt, "released") {
				r := linkedAt.Add(time.Duration(rapid.IntRange(0, 180).Draw(rt, "releaseDeltaSec")) * time.Second)
				relAt = &r
			}
			if rapid.Bool().Draw(rt, "dismissed") {
				d := linkedAt.Add(time.Second)
				disAt = &d
			}
			startErr := ""
			if rapid.Bool().Draw(rt, "startError") {
				startErr = "spawn failed"
			}
			if tempRelink && sid == targetSid && relAt == nil && disAt == nil {
				tempLinkedAt = linkedAt
			}
			var aliases []string
			if aliased && !recordedLink && sid == "s1" && rapid.Bool().Draw(rt, "hasAlias") {
				aliases = []string{"current"}
			}
			agents = append(agents, AgentLink{
				machineID: "box", sessionID: sid, aliases: aliases, linkedAt: linkedAt,
				releasedAt: relAt, dismissedAt: disAt, startError: startErr,
			})
		}

		ask := decision(asked)
		ask.MachineID, ask.SessionID, ask.AcceptedAt = targetMid, targetSid, answered
		priorKnown := rapid.Bool().Draw(rt, "priorAgentsKnown")
		var prior []assistantwire.SessionRef
		if priorKnown && rapid.Bool().Draw(rt, "withPriorAgents") {
			prior = []assistantwire.SessionRef{{MachineID: "box", SessionID: "s1"}}
			if rapid.Bool().Draw(rt, "priorHelperS2") {
				prior = append(prior, assistantwire.SessionRef{MachineID: "box", SessionID: "s2"})
			}
		}
		ask.PriorAgents = prior
		ask.PriorAgentsKnown = priorKnown
		ask.Answer = &agentdelivery.DecisionAnswerReceipt{
			Delivery: "blocked", Choice: "A", Answer: "A", DecisionAskedAt: asked,
			ProbeMachine: targetMid, ProbeSession: probeSid, ProbeLinkSession: linkSid,
			ProbeLinkedAt: probeLinkedAt, TemporaryLinkedAt: tempLinkedAt,
		}
		task := NewTask(nil, nil, "").WithAgents(agents)
		if rapid.Bool().Draw(rt, "incompleteAliasInventory") {
			task = task.WithSessionAliases("box", nil, false)
		}

		waits := ask.BlockedWaits(task)
		if !priorKnown && !waits {
			rt.Fatalf("legacy ask without PriorAgentsKnown cleared unexpectedly")
		}
		released := ask.BlockedTargetReleased(task)
		uncertain := ask.blockedTargetUncertain(task)
		replayErr := ask.BlockedReplayErr(task, true, errStale, errReleased)
		guard := ask.BlockedGuard(task)

		// Invariant 1: Guard and ReplayErr must strictly agree.
		if guard != (replayErr == nil) {
			rt.Fatalf("BlockedGuard=%v disagrees with BlockedReplayErr=%v", guard, replayErr)
		}
		// Invariant 2: Superseded (!waits) must always yield staleErr, never nil.
		if !waits && replayErr != errStale {
			rt.Fatalf("!BlockedWaits yielded replayErr=%v, want staleErr", replayErr)
		}
		// Invariant 3: Released or uncertain target must never allow retry; uncertain must hold card open.
		if (released || uncertain) && (replayErr == nil || guard) {
			rt.Fatalf("released/uncertain target allowed retry: released=%v uncertain=%v replayErr=%v guard=%v", released, uncertain, replayErr, guard)
		}
		if uncertain && (!waits || released || replayErr != errReleased) {
			rt.Fatalf("uncertain target violated fail-safe: waits=%v released=%v replayErr=%v", waits, released, replayErr)
		}
		// Invariant 4: BlockedSubmitErr maps early-stop and completedErr to replayErr.
		if got := ask.BlockedSubmitErr(task, true, nil, true, errCompleted, errStale, errReleased); got != replayErr {
			rt.Fatalf("BlockedSubmitErr(early)=%v, want %v", got, replayErr)
		}
		if got := ask.BlockedSubmitErr(task, true, errCompleted, false, errCompleted, errStale, errReleased); got != replayErr {
			rt.Fatalf("BlockedSubmitErr(completed)=%v, want %v", got, replayErr)
		}
		// Invariant 5: Active matching target always keeps BlockedWaits=true and BlockedTargetReleased=false.
		if explicitTarget {
			if idx, state := ask.resolveBlockedTarget(task, targetMid, cmp.Or(linkSid, probeSid), answered); state == targetMatched {
				ag := agents[idx]
				if ag.releasedAt == nil && ag.dismissedAt == nil && ask.matchesTargetLink(ag.linkedAt) && (!waits || released || replayErr != nil) {
					rt.Fatalf("active matching target %+v blocked retry: waits=%v released=%v err=%v", ag, waits, released, replayErr)
				}
			}
		} else {
			for _, ag := range agents {
				if ag.releasedAt == nil && ag.dismissedAt == nil && !ag.linkedAt.After(answered) && (!waits || released || replayErr != nil) {
					rt.Fatalf("active pre-answer target %+v blocked retry: waits=%v released=%v err=%v", ag, waits, released, replayErr)
				}
			}
		}
	})
}

// A rework is given the whole wait its caller asks for, whatever the caller's own context allows, and still ends when a
// newer decision takes over.
func TestStartReworkKeepsTheWholeWait(t *testing.T) {
	b := NewBook(nil, new(roundbind.Judging), t.Logf)
	caller, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	ctx, stop := b.StartRework(caller, "todo_1", 21*time.Minute)
	defer stop()
	if end, ok := ctx.Deadline(); !ok || time.Until(end) < 20*time.Minute {
		t.Fatalf("the rework ends in %s, want 21m", time.Until(end))
	}
	b.CancelRework("todo_1")
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("after a newer decision the rework's context = %v, want canceled", ctx.Err())
	}
}
