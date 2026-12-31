package schedule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// scriptScopeReviewBytes is the exact fixed field order and JSON encoding of
// the approval digest. The ten fields are Manager, TaskID, Definition,
// Generation, Owner, Consumer, AllowManual, EventSource, Manifest, Program.
// EventSource and Manifest use `json:",omitempty"` with their Go field names,
// so an empty value is absent and must not shift the bytes of old grants.
const scriptScopeReviewBytesEmptyEventSource = `{"Manager":"manager","TaskID":"task","Definition":"daily-0900","Generation":1,"Owner":"slot","Consumer":"metrics","AllowManual":false,"Program":{"machine_id":"node","interpreter":"/bin/sh","source":"printf test","args":["value"],"directory":"/work","timeout_seconds":10,"output":"json_v1"}}`

const scriptScopeReviewBytesWithEventSource = `{"Manager":"manager","TaskID":"task","Definition":"daily-0900","Generation":1,"Owner":"slot","Consumer":"metrics","AllowManual":false,"EventSource":"workspace.delivery.merged","Program":{"machine_id":"node","interpreter":"/bin/sh","source":"printf test","args":["value"],"directory":"/work","timeout_seconds":10,"output":"json_v1"}}`

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestScriptScopeEventSourceReviewBytesPinLegacyAndEventGrant locks the review
// JSON bytes and SHA-256 approval digest for both the empty EventSource (old
// module tasks and ordinary scripts) and a non-empty one. Field order, casing
// and omission rules must never change without invalidating every live grant.
func TestScriptScopeEventSourceReviewBytesPinLegacyAndEventGrant(t *testing.T) {
	empty := reviewedScriptScope()
	emptyBytes, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if string(emptyBytes) != scriptScopeReviewBytesEmptyEventSource {
		t.Fatalf("empty EventSource review bytes drifted:\ngot:  %s\nwant: %s", emptyBytes, scriptScopeReviewBytesEmptyEventSource)
	}
	if got := digestHex(emptyBytes); got != "bacd5ed4f723a3cff50cd9fccb163cc56c0766694ac9e10d3d861c7694cac99e" {
		t.Fatalf("empty EventSource digest = %s", got)
	}

	withEvent := reviewedScriptScope()
	withEvent.EventSource = "workspace.delivery.merged"
	if !withEvent.valid() {
		t.Fatal("valid EventSource scope rejected")
	}
	eventBytes, err := json.Marshal(withEvent)
	if err != nil {
		t.Fatal(err)
	}
	if string(eventBytes) != scriptScopeReviewBytesWithEventSource {
		t.Fatalf("non-empty EventSource review bytes drifted:\ngot:  %s\nwant: %s", eventBytes, scriptScopeReviewBytesWithEventSource)
	}
	if got := digestHex(eventBytes); got != "6f545153ca56e3c67634d4968e4828fcc56c7ab24e9d6f47e66fab910e4b43a7" {
		t.Fatalf("event EventSource digest = %s", got)
	}

	// The approval challenge and grant digest are the same bytes: an event
	// scope never matches an old empty-EventSource grant and vice versa.
	now := time.Unix(1000, 0)
	challenge, ok := prepareScriptReview(withEvent, "review-event", now.Add(time.Minute))
	if !ok {
		t.Fatal("event scope review rejected")
	}
	yes := true
	grant, ok := challenge.approve("review-event", proto.Resolution{Allow: &yes}, now)
	if !ok {
		t.Fatal("approve event scope")
	}
	if !grant.matches(withEvent) {
		t.Fatal("event grant did not match its own scope")
	}
	if grant.matches(empty) {
		t.Fatal("event grant matched the legacy empty-EventSource scope")
	}
	legacyChallenge, ok := prepareScriptReview(empty, "review-legacy", now.Add(time.Minute))
	if !ok {
		t.Fatal("legacy scope review rejected")
	}
	legacyGrant, ok := legacyChallenge.approve("review-legacy", proto.Resolution{Allow: &yes}, now)
	if !ok {
		t.Fatal("approve legacy scope")
	}
	if legacyGrant.matches(withEvent) {
		t.Fatal("legacy grant matched the event scope")
	}
}
