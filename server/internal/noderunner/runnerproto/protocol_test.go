package runnerproto

import (
	"encoding/json"
	"testing"
)

func TestReplayHoldJSONRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want string
	}{
		{"omitted", Request{Type: RequestHeartbeat}, `{"type":"heartbeat"}`},
		{"true", Request{Type: RequestHeartbeat, HoldReplay: ReplayHoldKeep}, `{"hold_replay":true,"type":"heartbeat"}`},
		{"false", Request{Type: RequestHeartbeat, HoldReplay: ReplayHoldRelease}, `{"hold_replay":false,"type":"heartbeat"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tc.want {
				t.Fatalf("marshal = %s, want %s", raw, tc.want)
			}
			var got Request
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.HoldReplay != tc.req.HoldReplay {
				t.Fatalf("unmarshal = %v, want %v", got.HoldReplay, tc.req.HoldReplay)
			}
		})
	}
	// Null clears an existing value.
	got := Request{Type: RequestHeartbeat, HoldReplay: ReplayHoldKeep}
	if err := json.Unmarshal([]byte(`{"type":"heartbeat","hold_replay":null}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.HoldReplay != ReplayHoldUnchanged {
		t.Fatalf("null did not clear HoldReplay: %v", got.HoldReplay)
	}
}
