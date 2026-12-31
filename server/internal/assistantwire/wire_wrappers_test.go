package assistantwire

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestOptionalTimeWireCompatibility(t *testing.T) {
	type doc struct {
		A OptionalTime `json:"a,omitzero"`
		B OptionalTime `json:"b"`
	}
	// Zero value omits with omitzero and marshals null without.
	raw, err := json.Marshal(doc{})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"b":null}` {
		t.Fatalf("zero marshal = %s, want {\"b\":null}", raw)
	}

	ts := time.Date(2026, 12, 31, 15, 4, 5, 123000000, time.UTC)
	d := doc{A: OptionalTimeOf(ts), B: OptionalTimeOf(ts)}
	raw, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var round doc
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if !round.A.Equal(OptionalTimeOf(ts)) || !round.B.Equal(OptionalTimeOf(ts)) {
		t.Fatalf("round-trip = %+v, want %v", round, ts)
	}

	// JSON null clears an existing non-zero timestamp (matching *time.Time).
	if err := json.Unmarshal([]byte(`{"a":null,"b":null}`), &round); err != nil {
		t.Fatal(err)
	}
	if !round.A.IsZero() || !round.B.IsZero() {
		t.Fatalf("null did not clear existing OptionalTime: %+v", round)
	}
}

func TestTodoUpdatePatchWireCompatibility(t *testing.T) {
	var f TodoUpdateFields
	input := `{"id":"todo_1","title":"New title","notes":null,"after":["a","b"],"ask_valid":true}`
	if err := json.Unmarshal([]byte(input), &f); err != nil {
		t.Fatal(err)
	}
	if string(f.Title.Raw()) != `"New title"` {
		t.Fatalf("title = %s", f.Title)
	}
	if f.Notes == nil || string(f.Notes.Raw()) != "null" {
		t.Fatalf("notes = %v (%s), want explicit null", f.Notes != nil, f.Notes)
	}
	if f.Due != nil {
		t.Fatalf("omitted due = %s, want nil", f.Due)
	}
	if !f.SourceCheck() {
		t.Fatal("SourceCheck() = false, want true when ask_valid is present")
	}
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"title":"New title"`) || !strings.Contains(string(out), `"notes":null`) {
		t.Fatalf("marshal = %s", out)
	}
}

func TestRawPayloadAndReadScopeSelectorWireCompatibility(t *testing.T) {
	in := AgentStartInput{ReadScopes: ReadScopeSelector(`{"spaces":["work"]}`)}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out AgentStartInput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if string(out.ReadScopes.Raw()) != `{"spaces":["work"]}` {
		t.Fatalf("ReadScopes = %s", out.ReadScopes)
	}

	wc := WaitingCard{ID: "t1", Manager: "m1", Version: "v1", Task: RawPayload(`{"id":"t1"}`)}
	raw, err = json.Marshal(wc)
	if err != nil {
		t.Fatal(err)
	}
	var wcOut WaitingCard
	if err := json.Unmarshal(raw, &wcOut); err != nil {
		t.Fatal(err)
	}
	if string(wcOut.Task.Raw()) != `{"id":"t1"}` {
		t.Fatalf("WaitingCard.Task = %s", wcOut.Task)
	}
}

func TestTypedOptionalBoolContractsWireCompatibility(t *testing.T) {
	// TodosConfig: unset omits, explicit false/true encode as booleans.
	var empty TodosConfig
	raw, err := json.Marshal(empty)
	if err != nil || string(raw) != `{}` {
		t.Fatalf("empty TodosConfig = %s, %v", raw, err)
	}
	cfg := TodosConfig{
		SoftBinding:          proto.BoolTrue,
		AllowMultiAgentReuse: proto.BoolFalse,
		DecisionBridge: &DecisionBridgeConfig{
			Enabled:           proto.BoolTrue,
			SyncApprovals:     proto.BoolFalse,
			SyncTodoDecisions: proto.BoolTrue,
		},
	}
	raw, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var decoded TodosConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.SoftBindingOn() || decoded.AllowMultiAgentReuseOn() ||
		decoded.AllowMultiAgentReuse != proto.BoolFalse ||
		!decoded.DecisionBridge.On() || decoded.DecisionBridge.SyncApprovalsOn() ||
		!decoded.DecisionBridge.SyncTodoDecisionsOn() {
		t.Fatalf("decoded TodosConfig = %+v", decoded)
	}

	// LabExpectations: tri-state JSON null / false / true round-trip.
	var le LabExpectations
	if err := json.Unmarshal([]byte(`{"expected_work_guide":true,"expected_agents_highlights":false,"expected_timeline_highlights":null}`), &le); err != nil {
		t.Fatal(err)
	}
	if le.ExpectedWorkGuide != LabOn || le.ExpectedAgentsHighlights != LabOff || le.ExpectedTimelineHighlights != LabUnset || le.ExpectedReadableWorkRows != LabUnset {
		t.Fatalf("decoded LabExpectations = %+v", le)
	}

	// WorkerReportBase: urgent tri-state + unknown kind passthrough.
	var rep WorkerReportBase
	if err := json.Unmarshal([]byte(`{"kind":"future_kind","urgent":false}`), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Kind != "future_kind" || rep.Kind.Valid() || rep.Urgent != proto.BoolFalse {
		t.Fatalf("decoded WorkerReportBase = %+v", rep)
	}
}

func TestTypedEnumValidAndUnknownPassthrough(t *testing.T) {
	if !CardMetadataKindQuestion.Valid() || CardMetadataKind("future").Valid() {
		t.Fatal("CardMetadataKind.Valid mismatch")
	}
	if !CardMetadataStatusPending.Valid() || CardMetadataStatus("future").Valid() {
		t.Fatal("CardMetadataStatus.Valid mismatch")
	}
	if !CardAttemptStatusDispatched.Valid() || CardAttemptStatus("future").Valid() {
		t.Fatal("CardAttemptStatus.Valid mismatch")
	}
	if !AutoReviewDispositionWaiver.Valid() || AutoReviewDispositionKind("future").Valid() {
		t.Fatal("AutoReviewDispositionKind.Valid mismatch")
	}
	if !AutoReviewRunStateClean.Valid() || AutoReviewRunState("future").Valid() {
		t.Fatal("AutoReviewRunState.Valid mismatch")
	}
	if !DispatchPhaseInitial.Valid() || DispatchPhase("future").Valid() {
		t.Fatal("DispatchPhase.Valid mismatch")
	}
	if !WorkerReportDone.Valid() || WorkerReportKind("future").Valid() {
		t.Fatal("WorkerReportKind.Valid mismatch")
	}
	if !HealthOfflineCacheKindSummary.Valid() || HealthOfflineSnapshotKind("future").Valid() {
		t.Fatal("HealthOfflineSnapshotKind.Valid mismatch")
	}
	if !InboxForwardStatusForwarded.Valid() || InboxForwardReceiptStatus("future").Valid() {
		t.Fatal("InboxForwardReceiptStatus.Valid mismatch")
	}
	if !KBAgentMatchMemory.Valid() || KBAgentMatchKind("future").Valid() {
		t.Fatal("KBAgentMatchKind.Valid mismatch")
	}
	if !LarkxReviewErrorConfirm.Valid() || LarkxReviewErrorPolicy("future").Valid() {
		t.Fatal("LarkxReviewErrorPolicy.Valid mismatch")
	}
	if !AssistantMigrationLauncherAvailable.Valid() || AssistantMigrationLauncherState("future").Valid() {
		t.Fatal("AssistantMigrationLauncherState.Valid mismatch")
	}
	if !AssistantMigrationMappingExact.Valid() || AssistantMigrationMappingState("future").Valid() {
		t.Fatal("AssistantMigrationMappingState.Valid mismatch")
	}
	if !PhoneFallbackOffline.Valid() || PhoneFallbackFailureKind("future").Valid() {
		t.Fatal("PhoneFallbackFailureKind.Valid mismatch")
	}
	if !TraceQueryStatusError.Valid() || TraceQueryStatusFilter("future").Valid() {
		t.Fatal("TraceQueryStatusFilter.Valid mismatch")
	}
	if !TrackLauncherAuthNotLoggedIn.Valid() || TrackLauncherAuthStatus("future").Valid() {
		t.Fatal("TrackLauncherAuthStatus.Valid mismatch")
	}
}
