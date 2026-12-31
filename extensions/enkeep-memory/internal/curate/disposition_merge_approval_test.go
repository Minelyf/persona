package curate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func mergeApprovalRule(id string) *ledger.LedgerRule {
	return &ledger.LedgerRule{
		ID: id, Kind: ledger.KindRule, Status: ledger.StatusActive, Scope: "global",
		Text: "Synthetic proposal merge wording for " + id,
	}
}

func newMergeApprovalCurator(t *testing.T, keep *ledger.LedgerRule, drops ...*ledger.LedgerRule) *Curator {
	t.Helper()
	c, _ := newCurator(t, nil, "active")
	s := ledger.NewState()
	s.Rules[keep.ID] = keep
	for _, drop := range drops {
		if drop != nil {
			s.Rules[drop.ID] = drop
		}
	}
	if err := ledger.SaveState(c.St.Dir, s); err != nil {
		t.Fatal(err)
	}
	return c
}

func approvedMergeProposal(t *testing.T, keepID string, dropIDs ...string) *store.Proposal {
	t.Helper()
	raw, err := json.Marshal(Change{
		RuleID: keepID, Action: "merge", MergeRules: dropIDs,
		TargetText: "Synthetic user-approved merged wording",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &store.Proposal{ID: "proposal-merge-synthetic", Kind: "rule_reconcile", Status: "pending", Change: raw}
}

func TestUserApprovedMergeProposalMovesSupervisorDecidedRules(t *testing.T) {
	for _, tc := range []struct {
		name      string
		keepOwned bool
		dropOwned bool
	}{
		{name: "keep-owned", keepOwned: true},
		{name: "drop-owned", dropOwned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keep := mergeApprovalRule("lr-approval-keep")
			drop := mergeApprovalRule("lr-approval-drop")
			if tc.keepOwned {
				keep.SupervisorDecidedAt = "2026-12-30T00:00:00Z"
			}
			if tc.dropOwned {
				drop.SupervisorDecidedAt = "2026-12-30T00:00:00Z"
			}
			c := newMergeApprovalCurator(t, keep, drop)
			p := approvedMergeProposal(t, keep.ID, drop.ID)
			msg, err := c.apply(context.Background(), p, "accept", false, "synthetic-run", true)
			if err != nil {
				t.Fatal(err)
			}
			if msg != "已合入" {
				t.Fatalf("full merge result=%q, want 已合入", msg)
			}
			if p.Status != "accepted" {
				t.Fatalf("proposal status=%q", p.Status)
			}
			got := c.loadLedger()
			if got.Rules[drop.ID].Status != ledger.StatusRetired || got.Rules[drop.ID].MergedInto != keep.ID {
				t.Fatalf("owned drop was not merged: %+v", got.Rules[drop.ID])
			}
			if got.Rules[keep.ID].SupervisorDecidedAt != "" {
				t.Fatalf("user-approved merge left keep decided_at=%q", got.Rules[keep.ID].SupervisorDecidedAt)
			}
		})
	}
}

func TestAutomaticMergeStillSkipsSupervisorDecidedRules(t *testing.T) {
	for _, tc := range []struct {
		name      string
		keepOwned bool
		dropOwned bool
	}{
		{name: "keep-owned", keepOwned: true},
		{name: "drop-owned", dropOwned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keep := mergeApprovalRule("lr-automatic-keep")
			drop := mergeApprovalRule("lr-automatic-drop")
			if tc.keepOwned {
				keep.SupervisorDecidedAt = "2026-12-30T00:00:00Z"
			}
			if tc.dropOwned {
				drop.SupervisorDecidedAt = "2026-12-30T00:00:00Z"
			}
			s := ledger.NewState()
			s.Rules[keep.ID] = keep
			s.Rules[drop.ID] = drop
			if err := s.MergeRules(keep.ID, []string{drop.ID}, "Automatic merged wording", "", "", nil, "2026-12-30"); err != nil {
				t.Fatal(err)
			}
			if keep.Status != ledger.StatusActive || keep.MergedInto != "" ||
				drop.Status != ledger.StatusActive || drop.MergedInto != "" {
				t.Fatalf("automatic merge moved owned rules: keep=%+v drop=%+v", keep, drop)
			}
		})
	}
}

func TestUserApprovedMergeWithNoActualMergeStaysPending(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reason  string
		missing bool
		edit    func(*ledger.LedgerRule)
	}{
		{name: "hard", reason: "是硬规矩", edit: func(r *ledger.LedgerRule) { r.Status = ledger.StatusHard }},
		{name: "user-edited", reason: "是你改过的", edit: func(r *ledger.LedgerRule) { r.UserEdited = true }},
		{name: "retired", reason: "已退役", edit: func(r *ledger.LedgerRule) { r.Status = ledger.StatusRetired }},
		{name: "missing", reason: "未找到", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keep := mergeApprovalRule("lr-skip-keep")
			keep.SupervisorDecidedAt = "2026-12-30T00:00:00Z"
			keepRevision := keep.Revision
			drop := mergeApprovalRule("lr-skip-drop")
			if tc.edit != nil {
				tc.edit(drop)
			}
			if tc.missing {
				drop = nil
			}
			c := newMergeApprovalCurator(t, keep, drop)
			p := approvedMergeProposal(t, keep.ID, "lr-skip-drop")
			c.St.S.Proposals = append(c.St.S.Proposals, p)

			_, err := c.Decide(context.Background(), p.ID, "accept", "")
			if err == nil || !strings.Contains(err.Error(), tc.reason+"（lr-skip-drop）") {
				t.Fatalf("accept error=%v, want skip reason %q", err, tc.reason)
			}
			if tc.name != "missing" && !strings.Contains(err.Error(), "「"+string([]rune(drop.Text)[:19])+"…」") {
				t.Fatalf("error %q lacks rule text prefix", err)
			}
			gotProposal := c.St.S.Proposal(p.ID)
			if gotProposal.Status != "pending" || gotProposal.Decided != "" || gotProposal.ApplyLog != "" {
				t.Fatalf("failed no-op proposal was marked decided: %+v", gotProposal)
			}
			gotKeep := c.loadLedger().Rules[keep.ID]
			if gotKeep.Revision != keepRevision || gotKeep.SupervisorDecidedAt != keep.SupervisorDecidedAt {
				t.Fatalf("failed merge changed keep revision/decision: %+v", gotKeep)
			}
			if drop != nil {
				gotRule := c.loadLedger().Rules[drop.ID]
				if gotRule.Status != drop.Status || gotRule.MergedInto != "" {
					t.Fatalf("skipped rule changed: %+v", gotRule)
				}
			}
			if _, err := c.Decide(context.Background(), p.ID, "reject", ""); err != nil {
				t.Fatalf("proposal could not be handled after failed merge: %v", err)
			}
		})
	}
}

func TestUserApprovedPartialMergeReportsBothSets(t *testing.T) {
	keep := mergeApprovalRule("lr-partial-keep")
	merged := mergeApprovalRule("lr-partial-merged")
	merged.Text = "\n已合并规矩的中文正文内容超过二十个字符用于检查截断"
	hard := mergeApprovalRule("lr-partial-hard")
	hard.Status = ledger.StatusHard
	edited := mergeApprovalRule("lr-partial-edited")
	edited.UserEdited = true
	edited.Text = "已编辑规矩的中文正文内容超过二十个字符且必须保持完整"
	c := newMergeApprovalCurator(t, keep, merged, hard, edited)
	p := approvedMergeProposal(t, keep.ID, merged.ID, hard.ID, edited.ID)
	c.St.S.Proposals = append(c.St.S.Proposals, p)

	msg, err := c.Decide(context.Background(), p.ID, "accept", "")
	if err != nil {
		t.Fatal(err)
	}
	mergedPrefix := string([]rune(strings.ReplaceAll(strings.TrimSpace(merged.Text), "\n", " "))[:19]) + "…"
	editedPrefix := string([]rune(strings.ReplaceAll(strings.TrimSpace(edited.Text), "\n", " "))[:19]) + "…"
	if !utf8.ValidString(msg) || strings.Contains(msg, "\n") {
		t.Fatalf("merge report is not single-line valid UTF-8: %q", msg)
	}
	for _, want := range []string{
		"已合并：「" + mergedPrefix,
		"「" + editedPrefix + "」是你改过的（" + edited.ID + "）",
		merged.ID,
		"是硬规矩（" + hard.ID + "）",
		"是你改过的（" + edited.ID + "）",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("result %q does not contain %q", msg, want)
		}
	}
	if got := c.St.S.Proposal(p.ID); got.Status != "accepted" {
		t.Fatalf("partial merge proposal status=%q", got.Status)
	}
	st := c.loadLedger()
	if st.Rules[merged.ID].Status != ledger.StatusRetired || st.Rules[merged.ID].MergedInto != keep.ID {
		t.Fatalf("eligible rule was not merged: %+v", st.Rules[merged.ID])
	}
	if st.Rules[hard.ID].Status != ledger.StatusHard || st.Rules[hard.ID].MergedInto != "" {
		t.Fatalf("hard rule was merged: %+v", st.Rules[hard.ID])
	}
	if st.Rules[edited.ID].Status != ledger.StatusActive || st.Rules[edited.ID].MergedInto != "" ||
		st.Rules[edited.ID].Text != edited.Text {
		t.Fatalf("user-edited rule was changed: %+v", st.Rules[edited.ID])
	}
}

func TestUserApprovedEmptyMergeStaysPendingAndKeepsRule(t *testing.T) {
	keep := mergeApprovalRule("lr-empty-merge-keep")
	c := newMergeApprovalCurator(t, keep)
	p := approvedMergeProposal(t, keep.ID)
	c.St.S.Proposals = append(c.St.S.Proposals, p)

	_, err := c.Decide(context.Background(), p.ID, "accept", "")
	if err == nil || !strings.Contains(err.Error(), "没有待合并的规矩") {
		t.Fatalf("empty merge error=%v", err)
	}
	gotProposal := c.St.S.Proposal(p.ID)
	if gotProposal.Status != "pending" || gotProposal.Decided != "" || gotProposal.ApplyLog != "" {
		t.Fatalf("empty merge proposal was decided: %+v", gotProposal)
	}
	gotKeep := c.loadLedger().Rules[keep.ID]
	if gotKeep.Status != ledger.StatusActive || gotKeep.Revision != keep.Revision || gotKeep.MergedInto != "" {
		t.Fatalf("empty merge changed keep: %+v", gotKeep)
	}
}

func TestUserApprovedMergeReportsSameAndDuplicateSources(t *testing.T) {
	t.Run("drop equals keep", func(t *testing.T) {
		keep := mergeApprovalRule("lr-same-keep")
		c := newMergeApprovalCurator(t, keep)
		p := approvedMergeProposal(t, keep.ID, keep.ID)
		c.St.S.Proposals = append(c.St.S.Proposals, p)
		_, err := c.Decide(context.Background(), p.ID, "accept", "")
		if err == nil || !strings.Contains(err.Error(), "与保留规矩相同（"+keep.ID+"）") {
			t.Fatalf("same-rule merge error=%v", err)
		}
	})

	t.Run("duplicate source", func(t *testing.T) {
		keep := mergeApprovalRule("lr-dup-keep")
		drop := mergeApprovalRule("lr-dup-drop")
		c := newMergeApprovalCurator(t, keep, drop)
		p := approvedMergeProposal(t, keep.ID, drop.ID, drop.ID)
		c.St.S.Proposals = append(c.St.S.Proposals, p)
		msg, err := c.Decide(context.Background(), p.ID, "accept", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(msg, "已合并：") || !strings.Contains(msg, "未合并：") ||
			!strings.Contains(msg, "重复来源（"+drop.ID+"）") {
			t.Fatalf("duplicate-source report=%q", msg)
		}
	})
}
