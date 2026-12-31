package ledger

import (
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/inbox/record"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/rpc"
)

func chatWithReply() *item {
	return &item{ID: "a", Source: "chat", Kind: "dm", Title: "Example", Last: "1", Tier: record.TierAction, SuggestSeq: 1,
		Connector:  &assistantwire.InboxConnector{Thread: "t", CanReply: true},
		Suggestion: &record.InboxSuggestion{Version: 1, Kind: record.SuggestReply, Text: "A draft"}}
}

// confirm confirms the item's card with the user's own words, up to where the reply may be sent.
func confirm(t *testing.T, b *Book, version int, words, client string) (*Confirmation, error) {
	t.Helper()
	c, _, err := b.ConfirmReply(t.Context(), "a", NewResponse(version, &words, ReplyRules{}), NewReplyRequest(client, nil, "", ""))
	if err == nil && (c == nil || c.Attempt() == nil || !c.Attempt().Sending()) {
		t.Fatalf("version %d is not stored as sending: %+v", version, c)
	}
	return c, err
}

func inDoubt(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == assistantwire.CodeAssistantInDoubt
}

// Words that may have gone out already are not sent again: neither from their own card, also when the item moved on
// since, nor when the user writes them on a later one.
func TestUncertainReplyIsNotSentAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		version int
		words   string
		move    func(*item)
		sent    bool
	}{
		"the same card":                      {1, "Yes", func(*item) {}, false},
		"the same card, after a new message": {1, "Yes", func(it *item) { it.Last = "2" }, false},
		"a later card":                       {2, "Yes", laterCard, false},
		"other words on a later card":        {2, "No", laterCard, true},
	} {
		t.Run(name, func(t *testing.T) {
			it := chatWithReply()
			b, _, _ := loaded(t, it)
			c, err := confirm(t, b, 1, "Yes", "first")
			if err != nil {
				t.Fatal(err)
			}
			c.Settle(t.Context(), NewReplyOutcome(record.SuggestionUnknown, assistantwire.CodeAssistantInDoubt, false, 0), time.Now(), time.UTC)
			b.change(func() { tc.move(it) })
			_, err = confirm(t, b, tc.version, tc.words, "second")
			if tc.sent && err != nil || !tc.sent && !inDoubt(err) {
				t.Fatalf("sent again: want %v, got %v", tc.sent, err)
			}
		})
	}
}

func laterCard(it *item) {
	g := record.CopySuggestion(it.Suggestion)
	g.Version, g.Text = 2, "Another draft"
	it.Suggestion, it.SuggestSeq = g, 2
}

// The save of the reservation may wait behind another write. What changed meanwhile stops the reply.
func TestReservedReplyIsCheckedOnceMore(t *testing.T) {
	hidden := &assistantwire.InboxVisibilityConfig{Sources: []string{"chat"}, DirectChats: true}
	for name, tc := range map[string]struct {
		move func(*Book, *item)
		now  ReplyRules
		want error
	}{
		"nothing changed":    {func(*Book, *item) {}, ReplyRules{}, nil},
		"filed":              {func(_ *Book, it *item) { it.Done(time.Now(), "user") }, ReplyRules{}, record.ErrSuggestionStale},
		"gone":               {func(b *Book, it *item) { delete(b.items, it.ID) }, ReplyRules{}, record.ErrSuggestionStale},
		"a new card":         {func(_ *Book, it *item) { laterCard(it) }, ReplyRules{}, record.ErrSuggestionStale},
		"a new message":      {func(_ *Book, it *item) { it.Last = "2" }, ReplyRules{}, record.ErrReplyTargetChanged},
		"not to be read now": {func(*Book, *item) {}, NewReplyRules(nil, hidden), record.ErrSuggestionStale},
	} {
		t.Run(name, func(t *testing.T) {
			it := chatWithReply()
			b, _, _ := loaded(t, it)
			c, err := confirm(t, b, 1, "Yes", "first")
			if err != nil {
				t.Fatal(err)
			}
			b.change(func() { tc.move(b, it) })
			if err := c.StillAllowed(tc.now); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// Explicit target acknowledgment allows a full device to confirm a stale non-mail reply against the exact newer state
// the owner reviewed, while still failing closed on missing/older tokens, answer-only devices, mail targets, later
// messages before send, and non-target prior attempt failures.
func TestStaleReplyTargetAcknowledgement(t *testing.T) {
	setupStale := func(t *testing.T) (*Book, *item, string) {
		t.Helper()
		it := chatWithReply()
		it.Suggestion.SourceOf = record.SuggestionReplyTarget(it)
		b, _, _ := loaded(t, it)
		b.change(func() { it.Last = "2" })
		listed, ok := b.SnapshotItemListed(it.ID)
		if !ok || listed.Suggestion == nil || !listed.Suggestion.TargetStale || listed.Suggestion.TargetToken == "" {
			t.Fatalf("stale listed projection missing token: %+v", listed.Suggestion)
		}
		return b, it, listed.Suggestion.TargetToken
	}

	t.Run("rejects missing, outdated, and answer-only acknowledgements fail-closed", func(t *testing.T) {
		b, it, token := setupStale(t)
		if _, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, nil, ReplyRules{}), NewReplyRequest("c1", nil, "", "")); !errors.Is(err, record.ErrReplyTargetChanged) {
			t.Fatalf("unacknowledged stale confirm: got %v, want ErrReplyTargetChanged", err)
		}
		if _, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, nil, ReplyRules{}).AcknowledgeTarget("wrong-token"), NewReplyRequest("c2", nil, "", "")); !errors.Is(err, record.ErrReplyTargetChanged) {
			t.Fatalf("wrong token confirm: got %v, want ErrReplyTargetChanged", err)
		}
		if _, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, nil, ReplyRules{}).AnswerOnly(true, nil).AcknowledgeTarget(token), NewReplyRequest("c3", nil, "", "")); !errors.Is(err, record.ErrReplyTargetChanged) {
			t.Fatalf("answer-only device with token: got %v, want ErrReplyTargetChanged", err)
		}
		// Another message arrives after the owner saw token: the previously listed token must fail closed.
		b.change(func() { it.Last = "3" })
		if _, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, nil, ReplyRules{}).AcknowledgeTarget(token), NewReplyRequest("c4", nil, "", "")); !errors.Is(err, record.ErrReplyTargetChanged) {
			t.Fatalf("outdated token after newer message: got %v, want ErrReplyTargetChanged", err)
		}
	})

	t.Run("confirms with exact token, allows edits after target-change refusal, and still blocks later drift", func(t *testing.T) {
		b, it, token := setupStale(t)
		// Simulate an earlier confirm that failed mid-flight with reply_target_changed (delivered: none).
		b.change(func() {
			a := it.NewReplyAttempt(it.Suggestion, "Old draft", "prior-client")
			a.Status, a.Retryable, a.Code, a.Target = record.SuggestionFailed, false, "reply_target_changed", it.Suggestion.SourceOf
		})
		edited := "Reviewed the new message, still good to go."
		c, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, &edited, ReplyRules{}).AcknowledgeTarget(token), NewReplyRequest("ack-client", nil, "", ""))
		if err != nil {
			t.Fatalf("acknowledged stale confirm failed: %v", err)
		}
		if got := c.Attempt(); got == nil || got.Text != edited || got.ClientID != "ack-client" || !got.Sending() {
			t.Fatalf("unexpected reserved attempt after ack: %+v", got)
		}
		// Nothing else changed: StillAllowed passes.
		if err := c.StillAllowed(ReplyRules{}); err != nil {
			t.Fatalf("StillAllowed before drift: %v", err)
		}
		// Another message arrives before dispatch: StillAllowed still fails closed.
		b.change(func() { it.Last = "3" })
		if err := c.StillAllowed(ReplyRules{}); !errors.Is(err, record.ErrReplyTargetChanged) {
			t.Fatalf("StillAllowed after post-ack drift: got %v, want ErrReplyTargetChanged", err)
		}
	})

	t.Run("never bypasses mail fixed targets or non-target attempt failures", func(t *testing.T) {
		it := chatWithReply()
		it.Source, it.Kind, it.Connector = "mail", record.KindMail, nil
		it.Mail = &record.InboxMail{AccountID: "a1", Mailbox: "INBOX", UIDs: []uint32{89}}
		it.Suggestion.MailTarget = record.MailTargetOf(it.Mail)
		it.Suggestion.SourceOf = record.SuggestionReplyTarget(it)
		b, _, _ := loaded(t, it)
		b.change(func() { it.Mail.UIDs = []uint32{88}; it.Last = "88" })
		token := record.ReplyTargetToken(it)
		if _, _, err := b.ConfirmReply(t.Context(), it.ID, NewResponse(1, nil, ReplyRules{}).AcknowledgeTarget(token), NewReplyRequest("mail-ack", nil, "", "")); !errors.Is(err, record.ErrMailReplyTargetChanged) {
			t.Fatalf("mail target with ack token: got %v, want ErrMailReplyTargetChanged", err)
		}

		b2, it2, token2 := setupStale(t)
		b2.change(func() {
			a := it2.NewReplyAttempt(it2.Suggestion, "Blocked", "blocked-client")
			a.Status, a.Retryable, a.Code, a.Target = record.SuggestionFailed, false, assistantwire.CodeInboxReplyPolicyBlocked, it2.Suggestion.SourceOf
		})
		if _, _, err := b2.ConfirmReply(t.Context(), it2.ID, NewResponse(1, nil, ReplyRules{}).AcknowledgeTarget(token2), NewReplyRequest("retry-blocked", nil, "", "")); err == nil {
			t.Fatal("policy-blocked attempt must not be bypassed by target acknowledgement")
		}
	})
}
