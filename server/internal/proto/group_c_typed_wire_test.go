package proto_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestGroupCProtoTypedWireCompatibility(t *testing.T) {
	t.Run("AgentCLIInstallState", func(t *testing.T) {
		idle := proto.AgentCLIInstallState{CLI: "claude", State: proto.AgentCLIStateIdle}
		if !idle.State.Valid() {
			t.Fatal("AgentCLIStateIdle must be Valid()")
		}
		raw, err := json.Marshal(idle)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "started_at") || strings.Contains(string(raw), "finished_at") || strings.Contains(string(raw), `"error"`) {
			t.Fatalf("zero optional fields leaked in %s", raw)
		}

		ts := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		var back proto.AgentCLIInstallState
		if err := json.Unmarshal([]byte(`{"cli":"claude","state":"future_state","error":"boom","started_at":"2026-12-31T10:00:00Z","finished_at":null}`), &back); err != nil {
			t.Fatal(err)
		}
		if back.State != "future_state" || back.State.Valid() || back.Error != "boom" || !back.StartedAt.Equal(ts) || !back.FinishedAt.IsZero() {
			t.Fatalf("decoded = %+v", back)
		}
	})

	t.Run("CausalTraceQuery and CausalTraceResult", func(t *testing.T) {
		q := proto.CausalTraceQuery{Status: "error"}
		raw, err := json.Marshal(q)
		if err != nil || string(raw) != `{"status":"error"}` {
			t.Fatalf("query JSON = %s (%v)", raw, err)
		}

		emptyRes := proto.CausalTraceResult{Spans: []proto.CausalTraceSpan{}}
		raw, err = json.Marshal(emptyRes)
		if err != nil || strings.Contains(string(raw), "earliest_retained_at") {
			t.Fatalf("zero EarliestRetainedAt must omit key: %s (%v)", raw, err)
		}
		ts := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
		fullRes := proto.CausalTraceResult{Spans: []proto.CausalTraceSpan{}, EarliestRetainedAt: ts}
		raw, err = json.Marshal(fullRes)
		if err != nil || !strings.Contains(string(raw), `"earliest_retained_at":"2026-12-31T11:00:00Z"`) {
			t.Fatalf("non-zero EarliestRetainedAt JSON = %s (%v)", raw, err)
		}
	})

	t.Run("PersonaControlElement and PersonaControlStatus", func(t *testing.T) {
		el := proto.PersonaControlElement{Ref: "e:1", Role: "AXButton"}
		raw, err := json.Marshal(el)
		if err != nil || string(raw) != `{"ref":"e:1","role":"AXButton"}` {
			t.Fatalf("element JSON = %s (%v)", raw, err)
		}
		st := proto.PersonaControlStatus{Available: true, LastError: "human_preempted"}
		raw, err = json.Marshal(st)
		if err != nil || !strings.Contains(string(raw), `"last_error":"human_preempted"`) {
			t.Fatalf("status JSON = %s (%v)", raw, err)
		}
	})

	t.Run("UsageAccountUse CoolingUntil", func(t *testing.T) {
		standby := proto.UsageAccountUse{State: proto.UsageAccountStandby}
		raw, err := json.Marshal(standby)
		if err != nil || strings.Contains(string(raw), "cooling_until") {
			t.Fatalf("zero CoolingUntil must omit key: %s (%v)", raw, err)
		}
		ts := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
		cooling := proto.UsageAccountUse{State: proto.UsageAccountCooling, CoolingUntil: ts}
		raw, err = json.Marshal(cooling)
		if err != nil || !strings.Contains(string(raw), `"cooling_until":"2026-12-31T12:00:00Z"`) {
			t.Fatalf("cooling JSON = %s (%v)", raw, err)
		}
	})
}
