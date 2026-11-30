package stateadapt

import (
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/todo/state"
	"github.com/nwverse/persona/server/internal/domainkit/opt"
)

// LegacyCompletion translates the old completion columns. Seen must cover the completion round.
func LegacyCompletion(done bool, by string, seen bool, startError string) state.LegacyCompletion {
	return state.ParseLegacyCompletion(done, by, seen, startError)
}

// LegacyActivity translates the old schedule and supervision ledger. A wait is restored only from a durable round.
func LegacyActivity(someday bool, supervision, todoID, latestReview, ownerWait, ownerAsk string) state.LegacyActivity {
	var observed opt.Option[state.ExecutionState]
	var r review
	_ = json.Unmarshal([]byte(latestReview), &r)
	if execution := legacyWait(todoID, supervision, r, ownerWait, ownerAsk); execution != nil {
		observed = opt.Some(execution)
	}
	return state.ParseLegacyActivity(someday, supervision, observed)
}

type review struct {
	CanWait      bool      `json:"can_wait"`
	RestateAt    time.Time `json:"restate_at"`
	At           time.Time `json:"at"`
	Verdict      string    `json:"verdict"`
	Until        time.Time `json:"until"`
	ParkEndedAt  time.Time `json:"park_ended_at"`
	RecheckAt    time.Time `json:"recheck_at"`
	HoldReleased bool      `json:"hold_released"`
	OwnerAnswer  string    `json:"owner_response"`
	Evidence     *struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
		URL    string `json:"url"`
	} `json:"evidence"`
}

func legacyWait(todoID, supervision string, r review, ownerWait, ownerAsk string) state.ExecutionState {
	if supervision == "needs_user" {
		var ask struct {
			AskedAt     time.Time `json:"asked_at"`
			ForBriefing bool      `json:"for_briefing"`
		}
		_ = json.Unmarshal([]byte(ownerAsk), &ask)
		if r.Verdict != supervision {
			r = review{}
		}
		if !r.RecheckAt.IsZero() || r.HoldReleased || !r.RestateAt.IsZero() && r.OwnerAnswer == "" {
			return nil
		}
		at, canWait := r.At, r.CanWait
		if !ask.AskedAt.IsZero() && !ask.AskedAt.Before(at) {
			at, canWait = ask.AskedAt, ask.ForBriefing
		}
		if !at.IsZero() {
			wait, _ := ownerInput("todo:decision@"+at.UTC().Format(time.RFC3339Nano), canWait)
			return wait
		}
	}
	if supervision == "parked" && r.Verdict == supervision && !r.At.IsZero() && r.ParkEndedAt.IsZero() {
		return legacyPark(todoID+"@"+r.At.UTC().Format(time.RFC3339Nano), r)
	}
	var stopped struct {
		Work time.Time `json:"work"`
	}
	if json.Unmarshal([]byte(ownerWait), &stopped) == nil && !stopped.Work.IsZero() {
		wait, _ := agentInput("todo:supervisor@"+stopped.Work.UTC().Format(time.RFC3339Nano), "supervisor")
		return wait
	}
	return nil
}

func legacyPark(round string, r review) state.ExecutionState {
	source, ref := "legacy_supervision", round
	var wakeAt *int64
	wake := "manual"
	if r.Evidence != nil && r.Evidence.Kind != "" && r.Evidence.Target != "" {
		source, ref = r.Evidence.Kind, r.Evidence.Target
		if r.Evidence.URL != "" {
			ref = r.Evidence.URL
		}
		wake = "on_event"
	}
	if ns := r.Until.UnixNano(); ns != 0 && time.Unix(0, ns).Equal(r.Until) {
		wake, wakeAt = "at_time", &ns
	}
	wait, _ := externalWait(source, ref, wake, wakeAt)
	return wait
}
