package bgjobwire_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	w "github.com/nwverse/persona/server/internal/bgjobwire"
)

func TestSupervisedJobsWakeRoundTrip(t *testing.T) {
	want := w.Wake{JobID: "one", Supervisor: "lead", IncidentSeq: 3, Reminder: 2, AlertState: "paused", ReasonCode: "stop_file"}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got w.Wake
	if err = json.Unmarshal(b, &got); err != nil || got != want {
		t.Fatal(got, err)
	}
}

func TestOptionalTimeJSONAndSQLRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 31, 15, 4, 5, 123456000, time.UTC)
	j := w.Job{
		ID:               "job-1",
		ProbeKind:        w.ProbeKindBuiltin,
		AlertState:       w.AlertStateStalled,
		IncidentOpenedAt: w.TimeAt(at),
	}
	raw, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, `"approved_at":null`) || !strings.Contains(s, `"incident_opened_at":"2026-12-31T15:04:05.123456Z"`) {
		t.Fatalf("unexpected Job JSON: %s", s)
	}
	if strings.Contains(s, `"stopped_at"`) {
		t.Fatalf("unset StoppedAt should be omitted: %s", s)
	}
	var decoded w.Job
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ApprovedAt.IsSet() || !decoded.IncidentOpenedAt.Equal(at) || decoded.StoppedAt.IsSet() {
		t.Fatalf("unexpected decoded timestamps: %+v", decoded)
	}
	// Explicit null clears a previously set timestamp.
	if err := json.Unmarshal([]byte(`{"incident_opened_at":null}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.IncidentOpenedAt.IsSet() {
		t.Fatalf("explicit null did not clear IncidentOpenedAt: %+v", decoded.IncidentOpenedAt)
	}
	// SQL Value / Scan round-trip for nil and non-nil.
	var empty w.OptionalTime
	if v, err := empty.Value(); err != nil || v != nil {
		t.Fatalf("empty.Value() = %v, %v; want nil, nil", v, err)
	}
	if v, err := w.TimeAt(at).Value(); err != nil || !v.(time.Time).Equal(at) {
		t.Fatalf("TimeAt.Value() = %v, %v", v, err)
	}
	var scanned w.OptionalTime
	if err := scanned.Scan(at); err != nil || !scanned.Equal(at) {
		t.Fatalf("Scan(at) = %v, %v", scanned, err)
	}
	if err := scanned.Scan(nil); err != nil || scanned.IsSet() {
		t.Fatalf("Scan(nil) = %v, %v", scanned, err)
	}
}
