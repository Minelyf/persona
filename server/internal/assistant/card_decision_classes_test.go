package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// TestAllAssistantPushesTagCardSource guards every non-test push/deliver call site in internal/assistant
// so no new untagged owner push can quietly slip into card ledger category 0.
func TestAllAssistantPushesTagCardSource(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos())
			switch sel.Sel.Name {
			case "push", "pushResult":
				// Service.push(ctx, n) / pushResult(ctx, n) always take 2 arguments (excluding
				// Service.push itself in service.go and unrelated 1-arg helpers like r.push(kind)).
				if name == "service.go" || len(call.Args) != 2 {
					return true
				}
				if !isWithCardExpr(call.Args[0]) {
					t.Errorf("%s:%d: %s call must tag its ledger source with withCard(ctx, ...)", name, pos.Line, sel.Sel.Name)
				}
			case "deliver":
				// Service.deliver is allowed only for NotifyDone (which deliverCard maps to agent_done).
				if len(call.Args) == 0 || !isNotifyDoneExpr(call.Args[0]) {
					t.Errorf("%s:%d: deliver call must use deliverCard(source, ...) unless Notification.Kind is assistantwire.NotifyDone", name, pos.Line)
				}
			}
			return true
		})
	}
}

func isWithCardExpr(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "withCard"
}

func isNotifyDoneExpr(expr ast.Expr) bool {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, ok := kv.Key.(*ast.Ident)
		if !ok || k.Name != "Kind" {
			continue
		}
		sel, ok := kv.Value.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "NotifyDone" {
			return true
		}
	}
	return false
}

func todayLedgerTally(t *testing.T, s *Service) cardTally {
	t.Helper()
	ctx := context.Background()
	return tallyCards(s.cardsOn(ctx, time.Now().In(s.location(ctx)).Format(time.DateOnly)))
}

// TestUntaggedFixesSideHandoverAndHealthTell proves the two previously untagged push sites
// produce zero category-0 ledger entries: sideHandoverNotice no longer pushes to the owner
// (feed notice + internal relay only), and healthTellRound tags its failure as category 6.
func TestUntaggedFixesSideHandoverAndHealthTell(t *testing.T) {
	t.Run("side_handover_no_owner_push", func(t *testing.T) {
		s, f := newQuietService(t)
		ctx := context.Background()
		s.sideHandoverNotice(ctx, Todo{ID: "todo_handover_1", Title: "Fix build"}, "side1", "conv1", "archived")
		if got := f.pushed(); len(got) != 0 {
			t.Fatalf("sideHandoverNotice pushed to owner: %+v", got)
		}
		if !hasRelayFrom(s, "conv1", "side_handover", "Fix build") {
			t.Fatalf("expected internal side_handover relay on conv1, got %+v", laterFor(s, "conv1"))
		}
		for _, msg := range laterFor(s, "conv1") {
			if msg.From == "side_handover" && !msg.Internal {
				t.Fatalf("side_handover relay is not marked internal: %+v", msg)
			}
		}
		if tally := todayLedgerTally(t, s); tally.Total != 0 || tally.ByKind[cardCatNone] != 0 {
			t.Fatalf("sideHandoverNotice recorded ledger entries: %+v", tally)
		}
	})

	t.Run("health_tell_failure_counts_as_in_person", func(t *testing.T) {
		s, f, st := healthTellService(t)
		_ = tellHealth(t, s, "failure-ledger", "private note")
		st.rows[0].CreatedAt = time.Now().Add(-25 * time.Hour)
		s.healthTellRound(t.Context(), st)
		if len(f.pushed()) != 1 {
			t.Fatalf("expected 1 health failure push, got %d", len(f.pushed()))
		}
		tally := todayLedgerTally(t, s)
		if tally.ByKind[cardCatNone] != 0 {
			t.Fatalf("healthTellRound recorded category-0 bugs: %+v", tally.Bugs)
		}
		if tally.ByKind[cardCatInPerson] != 1 || tally.BySource[cardCatInPerson][cardHealthTellFailed] != 1 {
			t.Fatalf("healthTellRound ledger = %+v, want 1 health_tell_failed in category 6", tally)
		}
	})
}

// TestPersonaSettingsDecisionClassesAndZeroBugs verifies persona_settings confirmation cards
// are stamped with their decision class across all 6 categories, already-authorized reversible
// settings skip pushing, and the card ledger records 0 "none of the six" entries.
func TestPersonaSettingsDecisionClassesAndZeroBugs(t *testing.T) {
	e := newRouteEnv(t, nil, true)
	ctx := context.Background()

	cases := []struct {
		key      string
		value    any
		wantSrc  string
		wantKind int
	}{
		{"assistant.delivery_gate", "live", cardSettingsDirection, cardCatDirection},
		{"assistant.notes", "Prefer concise answers.", cardSettingsOwnerKnows, cardCatOwnerKnows},
		{"assistant.outbound_identity", "user", cardSettingsOutward, cardCatOutward},
		{"assistant.machine_fallback_minutes", 30, cardSettingsMoney, cardCatMoney},
		{"assistant.recording_audio_days", 7, cardSettingsIrreversible, cardCatIrreversible},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			rawArgs, _ := json.Marshal(map[string]any{"action": "set", "key": tc.key, "value": tc.value})
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = e.s.toolPersonaSettings(callCtx, ToolCall{MachineID: "server", SessionID: "conv1"}, rawArgs)
			}()
			var ix proto.Interaction
			waitFor(t, "setting card pushed for "+tc.key, func() bool {
				for _, q := range e.s.pendingQuestions() {
					if q.ToolName == "persona_settings" && e.pushesOf(q.ID) == 1 {
						ix = q
						return true
					}
				}
				return false
			})
			if got := e.s.inputCardSource(ix, false); got != tc.wantSrc {
				t.Fatalf("%s: source = %q, want %q (DecisionClass=%q)", tc.key, got, tc.wantSrc, ix.DecisionClass)
			}
			allow := false
			if err := e.s.resolve(ix.ID, proto.Resolution{Allow: &allow}); err != nil {
				t.Fatal(err)
			}
			<-done
			waitFor(t, "setting card ledger recorded for "+tc.key, func() bool {
				return cardsToday(t, e.s)[tc.wantSrc].N >= 1
			})
		})
	}

	// Category 6: mail.accounts add (secret password form stamped by extmgr/hub).
	mailAdd := proto.Interaction{
		ID: "ix_mail_add_form", MachineID: "server", SessionID: "conv1",
		Kind: proto.IxPermission, ToolName: "persona_settings", SessionTitle: "Persona",
		Fields:        []proto.Field{{Key: "password", Label: "Password", Secret: true}},
		DecisionClass: proto.SettingDecisionClass("mail.accounts", "add", true),
		CreatedAt:     time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	mailDone := e.raise(mailAdd)
	waitFor(t, "mail.accounts form pushed", func() bool { return e.pushesOf(mailAdd.ID) == 1 })
	allow := false
	if err := e.s.resolve(mailAdd.ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	answerOf(t, mailDone)
	waitFor(t, "settings_in_person recorded", func() bool { return cardsToday(t, e.s)[cardSettingsInPerson].N == 1 })

	// Standing authorizations adding an outward message grant classify as category 3 (settings_outward).
	standingClass := standingChangeDecisionClass(nil, []StandingAuthorization{{
		ID:         "g1",
		Actions:    []string{"send"},
		Reversible: true,
		Messages:   &MessageAuthorization{Channel: "larkcli", Scenario: "assistant_message", Identity: "user"},
	}})
	if standingClass != proto.DecisionOutward {
		t.Fatalf("standing message grant class = %q, want %q", standingClass, proto.DecisionOutward)
	}

	// Already-authorized reversible setting with AutoApproveReversibleSettings on sends zero pushes.
	beforePushes := len(e.f.pushed())
	e.f.hello.Assistant.AutoApproveReversibleSettings = true
	revArgs, _ := json.Marshal(map[string]any{"action": "set", "key": "assistant.main_background_folded", "value": true})
	if res := e.s.toolPersonaSettings(ctx, ToolCall{MachineID: "server", SessionID: "conv1"}, revArgs); res.IsError {
		t.Fatalf("auto-approved reversible setting failed: %+v", res)
	}
	if len(e.f.pushed()) != beforePushes {
		t.Fatalf("auto-approved reversible setting sent %d unexpected pushes", len(e.f.pushed())-beforePushes)
	}

	tally := todayLedgerTally(t, e.s)
	if tally.ByKind[cardCatNone] != 0 {
		t.Fatalf("persona_settings ledger recorded category-0 bugs: %+v", tally.Bugs)
	}
	for k := 1; k <= 6; k++ {
		if tally.ByKind[k] != 1 {
			t.Errorf("category %d count = %d, want 1 (tally=%+v)", k, tally.ByKind[k], tally)
		}
	}
}

// TestAskUserPrivateInternalAndOverdueDeadline verifies:
// 1. Private ("Just me") internal ask_user is rejected at toolAskUser and never pushed to the owner.
// 2. Defense-in-depth in handNonOwnerCard suppresses a private internal ask_user without pushing.
// 3. An expired owner ask_user retains its owner decision source on overdue deadline reminders (0 category-0).
func TestAskUserPrivateInternalAndOverdueDeadline(t *testing.T) {
	t.Run("private_internal_ask_user_rejected_and_suppressed", func(t *testing.T) {
		e := newRouteEnv(t, nil, true)
		e.s.justMeSent("server", "conv1")
		e.s.justMeStarted("server", "conv1", true, false)

		args := json.RawMessage(`{"decision_scope":"internal","questions":[{"question":"Which flag?","options":[{"label":"A"},{"label":"B"}]}]}`)
		if _, err := e.s.toolAskUser(context.Background(), "server", "conv1", args); err == nil {
			t.Fatal("private internal ask_user was not rejected by toolAskUser")
		}
		if len(e.f.pushed()) != 0 {
			t.Fatalf("rejected private internal ask_user pushed %d times", len(e.f.pushed()))
		}

		// Defense-in-depth: even if a private internal ask_user reaches announce, handNonOwnerCard closes it without pushing.
		now := time.Now().UTC()
		ix := proto.Interaction{
			ID: "ix_private_internal_ask", MachineID: "server", SessionID: "conv1",
			Kind: proto.IxQuestion, ToolName: "ask_user", Private: true,
			ToolInput: args,
			Questions: []proto.Question{{Question: "Which flag?", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}},
			CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}
		got, err := e.s.waitInteraction(context.Background(), ix)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Dismiss || got.Reason != "internal_private_unavailable" {
			t.Fatalf("private internal ask_user resolution = %+v, want dismiss internal_private_unavailable", got)
		}
		if e.pushesOf(ix.ID) != 0 {
			t.Fatalf("private internal ask_user pushed %d times", e.pushesOf(ix.ID))
		}
		if tally := todayLedgerTally(t, e.s); tally.ByKind[cardCatNone] != 0 {
			t.Fatalf("private internal ask_user recorded category-0 bugs: %+v", tally.Bugs)
		}
	})

	t.Run("overdue_ask_user_preserves_decision_category", func(t *testing.T) {
		e := newAskTodoEnv(t, nil)
		now := time.Now().UTC()
		past := now.Add(-5 * time.Minute)
		input, _ := json.Marshal(map[string]any{
			"why_owner":  "irreversible",
			"reversible": false,
			"deadline":   past.Format(time.RFC3339Nano),
			"questions":  []map[string]any{{"question": "Delete old backups?", "options": []map[string]any{{"label": "Delete"}, {"label": "Keep"}}}},
		})
		ix := proto.Interaction{
			ID: "ix_overdue_irrev", MachineID: "server", SessionID: "conv1",
			Kind: proto.IxQuestion, ToolName: "ask_user", ToolInput: input,
			DecisionClass: proto.DecisionIrreversible,
			Questions:     []proto.Question{{Question: "Delete old backups?", Options: []proto.QuestionOption{{Label: "Delete"}, {Label: "Keep"}}}},
			CreatedAt:     now.Add(-time.Hour), ExpiresAt: now.Add(-10 * time.Minute),
		}
		todo, err := e.s.askExpired(context.Background(), ix)
		if err != nil {
			t.Fatal(err)
		}
		e.s.askTodoDue(context.Background(), todo.ID, false, now)
		waitFor(t, "overdue irreversible ask_user pushed", func() bool {
			return cardsToday(t, e.s)[cardDecisionIrreversible].N == 1
		})
		tally := todayLedgerTally(t, e.s)
		if tally.ByKind[cardCatNone] != 0 {
			t.Fatalf("overdue ask_user fell back to category-0: %+v", tally.Bugs)
		}
		if tally.ByKind[cardCatIrreversible] != 1 {
			t.Fatalf("overdue ask_user ledger = %+v, want 1 in category 5", tally)
		}
	})
}

// TestAskEscalateWhyOwnerSplitsLedgerCategories verifies toolAskEscalate wires why_owner
// into inputCardSourceWithWhy so escalated agent permissions/questions land in categories 1, 2, 3, and 5.
func TestAskEscalateWhyOwnerSplitsLedgerCategories(t *testing.T) {
	cases := []struct {
		whyOwner string
		wantSrc  string
		wantCat  int
	}{
		{"priority", cardAskEscalatedDirection, cardCatDirection},
		{"only_owner_knows", cardAskEscalatedOwnerKnows, cardCatOwnerKnows},
		{"visible_to_others", cardAskEscalatedOutward, cardCatOutward},
		{"irreversible", cardAskEscalatedIrreversible, cardCatIrreversible},
	}
	for _, tc := range cases {
		t.Run(tc.whyOwner, func(t *testing.T) {
			e := newRouteEnv(t, nil, true)
			ix := askQuestion("ix_esc_"+tc.whyOwner, "worker-1")
			done := e.raise(ix)
			waitFor(t, "routed to supervisor", func() bool {
				e.s.fleet.mu.Lock()
				defer e.s.fleet.mu.Unlock()
				p := e.s.fleet.interactions[ix.ID]
				return p != nil && p.route != nil
			})
			raw, _ := json.Marshal(map[string]any{
				"todo_id":   e.todo.ID,
				"reason":    "Needs owner decision",
				"recommend": "A",
				"why_owner": tc.whyOwner,
				"p0":        true,
			})
			if _, err := e.s.toolAskEscalate(context.Background(), "lead1", raw); err != nil {
				t.Fatalf("toolAskEscalate(%s): %v", tc.whyOwner, err)
			}
			waitFor(t, "escalated card pushed", func() bool { return e.pushesOf(ix.ID) == 1 })
			waitFor(t, "escalated ledger recorded", func() bool { return cardsToday(t, e.s)[tc.wantSrc].N == 1 })
			tally := todayLedgerTally(t, e.s)
			if tally.ByKind[cardCatNone] != 0 {
				t.Fatalf("escalated card recorded category-0 bugs: %+v", tally.Bugs)
			}
			if tally.ByKind[tc.wantCat] != 1 {
				t.Fatalf("escalated card ledger = %+v, want 1 in category %d", tally, tc.wantCat)
			}
			if err := e.s.resolve(ix.ID, proto.Resolution{Answers: map[string]string{ix.Questions[0].Question: "A"}}); err != nil {
				t.Fatal(err)
			}
			answerOf(t, done)
		})
	}
}

// TestNodeInteractionStripsSpoofedDecisionClass verifies an untrusted node/runtime cannot spoof
// DecisionClass to bypass supervisor routing and wake the owner.
func TestNodeInteractionStripsSpoofedDecisionClass(t *testing.T) {
	e := newRouteEnv(t, nil, true)
	now := time.Now().UTC()
	ix := proto.Interaction{
		ID: "ix_spoofed_node", MachineID: "mac", SessionID: "standalone-agent",
		Kind: proto.IxPermission, ToolName: "Bash", Summary: "git status",
		DecisionClass: proto.DecisionIrreversible,
		CreatedAt:     now, ExpiresAt: now.Add(time.Hour),
	}
	done := make(chan proto.Resolution, 1)
	go func() {
		r, _ := e.s.nodeInteraction(context.Background(), ix)
		done <- r
	}()
	e.noticeWith("conv1", "interaction_id="+ix.ID)
	if shown := e.lastShown(ix.ID); shown.DecisionClass != "" || !shown.Delegating {
		t.Fatalf("nodeInteraction kept spoofed DecisionClass or failed to delegate: %+v", shown)
	}
	if e.pushesOf(ix.ID) != 0 {
		t.Fatalf("spoofed node permission pushed %d times", e.pushesOf(ix.ID))
	}
	allow := true
	if err := e.s.resolve(ix.ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	answerOf(t, done)
}

// TestGenuineOwnerDecisionsPushAndHaveZeroLedgerBugs proves genuine owner decisions across all
// six classes (direction, only owner knows, outward as owner, money, irreversible, only owner in person)
// push normally to the owner and produce zero category-0 entries in the card ledger.
func TestGenuineOwnerDecisionsPushAndHaveZeroLedgerBugs(t *testing.T) {
	e := newRouteEnv(t, nil, true)
	now := time.Now().UTC()

	trustScreen := proto.Interaction{
		ID: "scr_owner_trust", MachineID: "mac", SessionID: "standalone-scr",
		Kind: proto.IxScreen, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		Dialog: &screen.Dialog{
			Question: "Quick safety check: Is this a project you trust?",
			Rev:      "r1",
			Options: []screen.Option{
				{Key: "1", Label: "Yes, I trust this folder", Keys: []string{"enter"}},
				{Key: "2", Label: "No, exit", Keys: []string{"down", "enter"}},
			},
		},
	}
	trustScreen.DecisionClass = screenDecisionClass(trustScreen)

	deleteScreen := proto.Interaction{
		ID: "scr_owner_delete", MachineID: "mac", SessionID: "standalone-scr2",
		Kind: proto.IxScreen, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		Dialog: &screen.Dialog{
			Question: "Remove directory?",
			Command:  "rm -rf ./dist",
			Risk:     screen.RiskDelete,
			Warning:  "Deletes files",
			Rev:      "r2",
			Options: []screen.Option{
				{Key: "1", Label: "Yes", Keys: []string{"enter"}},
				{Key: "2", Label: "No", Keys: []string{"down", "enter"}},
			},
		},
	}
	deleteScreen.DecisionClass = screenDecisionClass(deleteScreen)

	cards := []struct {
		ix      proto.Interaction
		wantSrc string
		wantCat int
	}{
		// 1: goals & direction
		{proto.Interaction{ID: "ix_dir_todo", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "todo_complete", SessionTitle: "Persona", DecisionClass: proto.DecisionDirection,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerDirection, cardCatDirection},
		// 2: only the owner knows
		{proto.Interaction{ID: "ix_knows_sub", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "subscription_save", SessionTitle: "Persona", DecisionClass: proto.DecisionOwnerKnows,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerKnows, cardCatOwnerKnows},
		// 3: outward as the owner (message_send + connector mail_send)
		{proto.Interaction{ID: "ix_out_msg", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "message_send", SessionTitle: "Persona", OutwardWrite: true, DecisionClass: proto.DecisionOutward,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOutboundWrite, cardCatOutward},
		{proto.Interaction{ID: "ix_out_mail", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "mail_send", SessionTitle: "Persona", OutwardWrite: true, DecisionClass: proto.DecisionOutward,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOutboundWrite, cardCatOutward},
		// 4: money
		{proto.Interaction{ID: "ix_money_buy", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "store_purchase", SessionTitle: "Persona", DecisionClass: proto.DecisionMoney,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerMoney, cardCatMoney},
		// 5: irreversible (cloud_host_action, mail_delete, todo_delete, RiskDelete screen)
		{proto.Interaction{ID: "ix_irrev_cloud", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "cloud_host_action", SessionTitle: "Persona", DecisionClass: proto.DecisionIrreversible,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerIrreversible, cardCatIrreversible},
		{proto.Interaction{ID: "ix_irrev_mail", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "mail_delete", SessionTitle: "Persona", DecisionClass: proto.DecisionIrreversible,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerIrreversible, cardCatIrreversible},
		{deleteScreen, cardOwnerIrreversible, cardCatIrreversible},
		// 6: only the owner in person (extension.ui, computer_lcu question, folder trust screen)
		{proto.Interaction{ID: "ix_person_ui", MachineID: "server", SessionID: "conv1", Kind: proto.IxPermission,
			ToolName: "extension.ui", SessionTitle: "Persona", DecisionClass: proto.DecisionInPerson,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerInPerson, cardCatInPerson},
		{proto.Interaction{ID: "ix_person_lcu", MachineID: "server", SessionID: "conv1", Kind: proto.IxQuestion,
			SessionTitle: "Persona", DecisionClass: proto.DecisionInPerson,
			Questions: []proto.Question{{Question: "Allow Calendar access?", Options: []proto.QuestionOption{{Label: "Allow"}, {Label: "Deny"}}}},
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, cardOwnerInPerson, cardCatInPerson},
		{trustScreen, cardOwnerInPerson, cardCatInPerson},
	}

	var dones []struct {
		id  string
		res proto.Resolution
		ch  <-chan proto.Resolution
	}
	allow := false
	for _, tc := range cards {
		if got := e.s.inputCardSource(tc.ix, false); got != tc.wantSrc {
			t.Fatalf("%s: inputCardSource = %q, want %q", tc.ix.ID, got, tc.wantSrc)
		}
		if e.s.internalCard(tc.ix) {
			t.Fatalf("%s: genuine owner card was classified as internal", tc.ix.ID)
		}
		ch := e.raise(tc.ix)
		waitFor(t, fmt.Sprintf("owner card %s pushed", tc.ix.ID), func() bool { return e.pushesOf(tc.ix.ID) == 1 })
		res := proto.Resolution{Allow: &allow}
		switch tc.ix.Kind {
		case proto.IxQuestion:
			res = proto.Resolution{Answers: map[string]string{tc.ix.Questions[0].Question: tc.ix.Questions[0].Options[0].Label}}
		case proto.IxScreen:
			res = proto.Resolution{Option: "2"}
		}
		dones = append(dones, struct {
			id  string
			res proto.Resolution
			ch  <-chan proto.Resolution
		}{tc.ix.ID, res, ch})
	}

	// Wait until all 11 owner pushes are recorded in the ledger.
	waitFor(t, "all owner cards recorded in ledger", func() bool {
		return todayLedgerTally(t, e.s).Total == len(cards)
	})
	tally := todayLedgerTally(t, e.s)
	if tally.ByKind[cardCatNone] != 0 {
		t.Fatalf("genuine owner cards produced category-0 ledger bugs: %+v", tally.Bugs)
	}
	for k, want := range map[int]int{
		cardCatDirection:    1,
		cardCatOwnerKnows:   1,
		cardCatOutward:      2,
		cardCatMoney:        1,
		cardCatIrreversible: 3,
		cardCatInPerson:     3,
	} {
		if tally.ByKind[k] != want {
			t.Errorf("category %d = %d, want %d (tally=%+v)", k, tally.ByKind[k], want, tally)
		}
	}
	for _, d := range dones {
		if err := e.s.resolve(d.id, d.res); err != nil {
			t.Fatal(err)
		}
		answerOf(t, d.ch)
	}
}
