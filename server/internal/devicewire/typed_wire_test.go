package devicewire_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestTypedWireJSONCompatibility(t *testing.T) {
	t.Run("SessionsListReply UpdateBusy", func(t *testing.T) {
		var unset devicewire.SessionsListReply
		if err := json.Unmarshal([]byte(`{"sessions":[]}`), &unset); err != nil {
			t.Fatal(err)
		}
		if unset.UpdateBusy != proto.BoolUnset {
			t.Fatalf("unset UpdateBusy = %v, want BoolUnset", unset.UpdateBusy)
		}
		raw, err := json.Marshal(unset)
		if err != nil || strings.Contains(string(raw), "update_busy") {
			t.Fatalf("unset UpdateBusy must be omitted: %s (%v)", raw, err)
		}

		for _, tc := range []struct {
			raw  string
			want proto.OptionalBool
			out  string
		}{
			{`{"sessions":[],"update_busy":false}`, proto.BoolFalse, `"update_busy":false`},
			{`{"sessions":[],"update_busy":true}`, proto.BoolTrue, `"update_busy":true`},
			{`{"sessions":[],"update_busy":null}`, proto.BoolUnset, ""},
		} {
			var got devicewire.SessionsListReply
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("%s: %v", tc.raw, err)
			}
			if got.UpdateBusy != tc.want {
				t.Fatalf("%s: UpdateBusy = %v, want %v", tc.raw, got.UpdateBusy, tc.want)
			}
			enc, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if tc.out == "" {
				if strings.Contains(string(enc), "update_busy") {
					t.Fatalf("%s: expected update_busy omitted, got %s", tc.raw, enc)
				}
			} else if !strings.Contains(string(enc), tc.out) {
				t.Fatalf("%s: expected %s in %s", tc.raw, tc.out, enc)
			}
		}
	})

	t.Run("WorktreeCreateParams Kind and OpenWorkspace", func(t *testing.T) {
		var p devicewire.WorktreeCreateParams
		if err := json.Unmarshal([]byte(`{"kind":"future-host","open_workspace":false}`), &p); err != nil {
			t.Fatal(err)
		}
		if p.Kind != "future-host" || p.Kind.Valid() || p.OpenWorkspace != proto.BoolFalse {
			t.Fatalf("decoded = %+v", p)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"kind":"future-host"`) || !strings.Contains(string(raw), `"open_workspace":false`) {
			t.Fatalf("round-trip = %s", raw)
		}
		p.OpenWorkspace = proto.BoolUnset
		raw, err = json.Marshal(p)
		if err != nil || strings.Contains(string(raw), "open_workspace") {
			t.Fatalf("unset open_workspace must omit key: %s (%v)", raw, err)
		}
	})

	t.Run("UsageTaskOutcomes enums, optional bools, and event detail", func(t *testing.T) {
		outcome := devicewire.UsageTaskOutcome{
			FirstPass:       proto.BoolUnset,
			AcceptanceState: devicewire.UsageAcceptanceOpen,
		}
		raw, err := json.Marshal(outcome)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"first_pass":null`) || !strings.Contains(string(raw), `"acceptance_state":"open"`) {
			t.Fatalf("unset outcome JSON = %s", raw)
		}
		advice := devicewire.UsageDispatchAdvice{At: "2026-12-31T00:00:00Z", Mode: "shadow"}
		raw, err = json.Marshal(advice)
		if err != nil || strings.Contains(string(raw), "matched") {
			t.Fatalf("unset advice matched must omit key: %s (%v)", raw, err)
		}
		advice.Matched = proto.BoolFalse
		raw, err = json.Marshal(advice)
		if err != nil || !strings.Contains(string(raw), `"matched":false`) {
			t.Fatalf("false advice matched JSON = %s (%v)", raw, err)
		}

		ev := devicewire.UsageTaskEvent{
			At:     "2026-12-31T00:00:00Z",
			Kind:   devicewire.UsageTaskEventKind("future_event"),
			Detail: devicewire.UsageTaskEventDetail{"summary": "ok", "round": 2},
		}
		if ev.Kind.Valid() {
			t.Fatalf("future event kind must not be Valid()")
		}
		raw, err = json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		var backEv devicewire.UsageTaskEvent
		if err := json.Unmarshal(raw, &backEv); err != nil {
			t.Fatal(err)
		}
		if backEv.Kind != "future_event" || backEv.Detail["summary"] != "ok" {
			t.Fatalf("event round-trip = %+v", backEv)
		}

		part := devicewire.UsageTokenPartition{TokenType: devicewire.UsageTokenTypeIn, SourceTotal: 10}
		if !part.TokenType.Valid() {
			t.Fatal("UsageTokenTypeIn must be Valid()")
		}
		gap := devicewire.UsageCoverageGap{Kind: devicewire.UsageCoverageGapServedModelMissing, Status: devicewire.UsageCoverageGapKnownMissing}
		if !gap.Kind.Valid() || !gap.Status.Valid() {
			t.Fatalf("gap enums must be Valid(): %+v", gap)
		}
		if !devicewire.UsageAttemptPhaseInitial.Valid() || !devicewire.UsageTaskStatusDelivered.Valid() || !devicewire.UsageTaskTypeUnknown.Valid() {
			t.Fatal("known usage enums must be Valid()")
		}
	})
}
