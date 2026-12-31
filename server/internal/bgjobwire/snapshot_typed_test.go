package bgjobwire_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	w "github.com/nwverse/persona/server/internal/bgjobwire"
)

func TestJobSnapshotTimestampsOmitZeroAndRoundTrip(t *testing.T) {
	empty := w.JobSnapshot{JobKey: "sync", State: w.StateRunning}
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"approved_at", "progress_at", "resume_at", "since"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("zero JobSnapshot unexpectedly serialized %q: %s", key, raw)
		}
	}

	var fromNull w.JobSnapshot
	if err := json.Unmarshal([]byte(`{"job_key":"sync","state":"running","approved_at":null,"progress_at":null,"resume_at":null,"since":null}`), &fromNull); err != nil {
		t.Fatal(err)
	}
	if !fromNull.ApprovedAt.IsZero() || !fromNull.ProgressAt.IsZero() || !fromNull.ResumeAt.IsZero() || !fromNull.Since.IsZero() {
		t.Fatalf("null timestamps decoded non-zero: %+v", fromNull)
	}

	ts := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	full := w.JobSnapshot{
		JobKey:     "sync",
		State:      w.StateResting,
		ApprovedAt: ts,
		ProgressAt: ts.Add(time.Minute),
		ResumeAt:   ts.Add(2 * time.Minute),
		Since:      ts.Add(-time.Minute),
	}
	raw, err = json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var back w.JobSnapshot
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !back.ApprovedAt.Equal(full.ApprovedAt) || !back.ProgressAt.Equal(full.ProgressAt) ||
		!back.ResumeAt.Equal(full.ResumeAt) || !back.Since.Equal(full.Since) {
		t.Fatalf("round-trip mismatch: got %+v want %+v", back, full)
	}
}
