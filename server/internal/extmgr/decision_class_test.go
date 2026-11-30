package extmgr

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestConnectorApprovalDecisionClass(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  proto.DecisionClass
	}{
		// Explicit local maintenance must stay untagged so it routes to the supervisor.
		{"enkeep_rerun", `{"force":true}`, ""},
		// Outward connector writes act as the owner (category 3).
		{"mail_send", `{"to":"user@example.com"}`, proto.DecisionOutward},
		{"github_comment", `{"body":"LGTM"}`, proto.DecisionOutward},
		{"lark_reply", `{"text":"ok"}`, proto.DecisionOutward},
		// Destructive/mutating connector writes are irreversible (category 5).
		{"mail_move", `{"folder":"Archive"}`, proto.DecisionIrreversible},
		{"mail_delete", `{"id":"m1"}`, proto.DecisionIrreversible},
		{"calendar_remove_event", `{"id":"e1"}`, proto.DecisionIrreversible},
		// Spending connector writes are money (category 4).
		{"store_purchase", `{"sku":"pro"}`, proto.DecisionMoney},
		// Other external connector writes still act under the owner's account (category 3).
		{"github_create_issue", `{"title":"bug"}`, proto.DecisionOutward},
	}
	for _, tc := range cases {
		got := connectorApprovalDecisionClass(tc.name, json.RawMessage(tc.input))
		if got != tc.want {
			t.Errorf("connectorApprovalDecisionClass(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestApproveCardWithClassStampsInteraction(t *testing.T) {
	var seen proto.Interaction
	h := &Manager{opts: Options{Ask: func(_ context.Context, ix proto.Interaction) (proto.Resolution, error) {
		seen = ix
		allow := true
		return proto.Resolution{Allow: &allow}, nil
	}}}

	r, _ := h.approveCardWithClass(context.Background(), asker{machine: "m1", session: "s1"}, "mail_send", "Send mail", json.RawMessage(`{}`), proto.DecisionOutward)
	if r.Allow == nil || !*r.Allow {
		t.Fatalf("mail_send was not allowed: %+v", r)
	}
	if seen.DecisionClass != proto.DecisionOutward || !seen.OutwardWrite {
		t.Fatalf("mail_send card = %+v, want DecisionOutward + OutwardWrite", seen)
	}

	r, _ = h.approveCardWithClass(context.Background(), asker{machine: "m1", session: "s1"}, "cloud_host_action", "Stop host", json.RawMessage(`{"action":"stop"}`), proto.DecisionIrreversible)
	if r.Allow == nil || !*r.Allow {
		t.Fatalf("cloud_host_action was not allowed: %+v", r)
	}
	if seen.DecisionClass != proto.DecisionIrreversible || seen.OutwardWrite {
		t.Fatalf("cloud_host_action card = %+v, want DecisionIrreversible without OutwardWrite", seen)
	}
}

func TestSubscriptionCardStampsDecisionClass(t *testing.T) {
	var seen []proto.Interaction
	h := &Manager{opts: Options{
		Logf: func(string, ...any) {},
		Ask: func(_ context.Context, ix proto.Interaction) (proto.Resolution, error) {
			seen = append(seen, ix)
			allow := false
			return proto.Resolution{Allow: &allow}, nil
		},
	}}
	ctx := context.Background()
	by := asker{machine: "m1", session: "s1"}
	if _, err := h.askSubscriptionCard(ctx, by, "Feed", "create", "Create feed", "sub1", func(context.Context) (string, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := h.askSubscriptionCard(ctx, by, "Feed", "delete", "Delete feed", "sub1", func(context.Context) (string, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("saw %d subscription cards, want 2", len(seen))
	}
	if seen[0].DecisionClass != proto.DecisionOwnerKnows {
		t.Errorf("create subscription class = %q, want %q", seen[0].DecisionClass, proto.DecisionOwnerKnows)
	}
	if seen[1].DecisionClass != proto.DecisionIrreversible {
		t.Errorf("delete subscription class = %q, want %q", seen[1].DecisionClass, proto.DecisionIrreversible)
	}
}

func TestAnswerComputerElicitStampsInPersonDecisionClass(t *testing.T) {
	var seen proto.Interaction
	h := &Manager{
		opts: Options{
			Logf: func(string, ...any) {},
			Ask: func(_ context.Context, ix proto.Interaction) (proto.Resolution, error) {
				seen = ix
				return proto.Resolution{Cancel: true}, nil
			},
		},
	}
	m := &Machine{cfg: MachineConfig{ID: "m1", Name: "Dev"}}
	params, _ := json.Marshal(map[string]any{
		"conversation": "s1",
		"params": map[string]any{
			"mode":    "form",
			"message": "Allow Calendar access?",
			"requestedSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"allow": map[string]any{"type": "boolean"}},
			},
		},
	})
	if _, err := h.answerComputerElicit(context.Background(), m, params); err != nil {
		t.Fatal(err)
	}
	if seen.DecisionClass != proto.DecisionInPerson {
		t.Fatalf("AnswerComputerElicit DecisionClass = %q, want %q (card=%+v)", seen.DecisionClass, proto.DecisionInPerson, seen)
	}
}
