// Package modeladapt maps stored job observations to model decisions.
//
//persona:layer adapter
package modeladapt

import (
	"time"

	"github.com/nwverse/persona/server/internal/assistant/bgjob/model"
	w "github.com/nwverse/persona/server/internal/bgjobwire"
)

// Record is the delivery plan for the current persisted episode.
type Record struct {
	Notify, Escalate, Hidden, Handled bool
	Target                            string
}

func Registration(j w.Job) w.Job {
	p := j.ProbeSpec
	if j.ManagementMode == "" {
		j.ManagementMode = "manual"
	}
	j.DedupKey = model.DedupKey(model.ParseProbe(string(j.ProbeKind), j.ProbeTarget), model.ParseSelector(p.JobKey, p.Source, p.Tool)).Wire()
	j.Title = model.ParseText(j.Title).Wire()
	j.AckNote = model.ParseText(j.AckNote).Wire()
	return j
}

func afterOpt(a, b w.OptionalTime) bool { return a.IsSet() && (!b.IsSet() || a.Time().After(b.Time())) }
func afterTimeOpt(a time.Time, b w.OptionalTime) bool {
	return !a.IsZero() && (!b.IsSet() || a.After(b.Time()))
}
func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

// Observe uses the manager observation time, never a future probe timestamp.
// A heartbeat can only reset the stall timer for sources without a cursor requirement.
func Observe(j w.Job, s w.JobSnapshot) w.Job {
	return observe(j, s, false, false, false, false)
}

// ObserveStartup keeps the manager's first-scan grace for probe outages while
// still recording when an unavailable interval began.
func ObserveStartup(j w.Job, s w.JobSnapshot) w.Job {
	return observe(j, s, true, false, false, false)
}

// ObserveWithRate adds a confirmed throughput regression to the ordinary
// progress decision. hold keeps a latched throughput episode open while a
// restarted tracker still lacks enough baseline evidence. workAdvanced lets a
// monotonically increasing processed counter serve as progress for lines that
// do not require a cursor.
func ObserveWithRate(j w.Job, s w.JobSnapshot, degraded, hold, workAdvanced bool) w.Job {
	return observe(j, s, false, degraded, hold, workAdvanced)
}

func observe(j w.Job, s w.JobSnapshot, inGrace, rateDegraded, rateHold, workAdvanced bool) w.Job {
	now := j.UpdatedAt
	previousObserved := j.ObservedState
	j.LastPolledAt = w.TimeAt(now)
	j.NextPollAt = now.Add(seconds(j.PollIntervalSec))
	if s.State == w.StateUnknown && s.ReasonCode == "idle" {
		j.IdleTicks++
		if j.IdleTicks > 1 {
			s.State = w.StatePaused
		}
	} else {
		j.IdleTicks = 0
	}
	s.Cursor = model.ParseText(s.Cursor).Wire()
	progress := model.ParseProgress(s.Cursor != "" && s.Cursor != j.LastCursor,
		(afterTimeOpt(s.ProgressAt, j.LastProgressAt) && !s.ProgressAt.After(now)) || workAdvanced, j.RequireCursorMove)
	if !j.CursorChangedAt.IsSet() || progress.Advanced() {
		j.CursorChangedAt = w.TimeAt(now)
	}
	if s.Cursor != "" {
		j.LastCursor = s.Cursor
	}
	if afterTimeOpt(s.ProgressAt, j.LastProgressAt) && !s.ProgressAt.After(now) {
		j.LastProgressAt = w.TimeAt(s.ProgressAt)
	}
	if afterTimeOpt(s.ApprovedAt, j.ApprovedAt) && !s.ApprovedAt.After(now) {
		j.ApprovedAt = w.TimeAt(s.ApprovedAt)
	}
	// A legal rest or disabled provider does not consume the next step budget.
	if s.State == w.StateRunning && (j.ObservedState == w.StateResting || j.ObservedState == w.StateUnavailable || j.ObservedState == w.StateUnknown) && j.AlertState == w.AlertStateHealthy {
		j.CursorChangedAt = w.TimeAt(now)
	}
	j.ObservedState = s.State
	resumeAt := s.ResumeAt
	if s.State == w.StateUnavailable && resumeAt.IsZero() {
		// An extension probe failure carries no schedule of its own. Keep the
		// last known rest window so an outage before an expected resume stays
		// healthy until that window and its step grace have actually elapsed.
		if j.ResumeAt.IsSet() {
			resumeAt = j.ResumeAt.Time()
		}
	}
	if !resumeAt.IsZero() {
		j.ResumeAt = w.TimeAt(resumeAt)
	} else {
		j.ResumeAt = w.OptionalTime{}
	}
	j.Summary = model.ParseText(s.Summary).Wire()
	j.ActionHint = model.ParseText(s.ActionHint).Wire()
	until := int64(0)
	if !resumeAt.IsZero() {
		until = int64(resumeAt.Sub(now).Seconds())
		if resumeAt.After(now.Add(seconds(j.MaxRestSec))) {
			until = int64(j.MaxRestSec) + 1
		}
		if resumeAt.Before(now.Add(-seconds(j.StepTimeoutSec))) {
			until = -int64(j.StepTimeoutSec) - 1
		}
	}
	observation := model.ParseObservation(string(s.State), string(j.AlertState), !resumeAt.IsZero(), progress.Advanced())
	window := model.ParseWindow(int64(now.Sub(j.CursorChangedAt.Time()).Seconds()), until, j.StepTimeoutSec, j.MaxRestSec)
	alert := w.AlertState(model.Decide(observation, window).Wire())
	expected := s.Expected || s.ReasonCode == "intentional_stop"
	switch {
	case expected:
		j.StoppedAt = w.OptionalTime{}
	case s.State == w.StateRunning || s.State == w.StateResting || s.State == w.StateCompleted:
		j.StoppedAt = w.OptionalTime{}
	case s.State == w.StateUnavailable:
		// Arm the timer for a line that was running or legitimately resting.
		// A resting line's expected resume bounds the healthy part of the
		// outage in unavailableStalled below.
		if previousObserved == w.StateRunning || previousObserved == w.StateResting {
			since := now
			if previousObserved == w.StateResting && j.ResumeAt.IsSet() {
				// Count only the interval after the advertised rest window;
				// healthy scheduled rest must not become "stopped for" time.
				since = j.ResumeAt.Time()
			}
			j.StoppedAt = w.TimeAt(since)
		}
	case !s.Since.IsZero() && !s.Since.After(now):
		j.StoppedAt = w.TimeAt(s.Since)
	case !j.StoppedAt.IsSet():
		j.StoppedAt = w.TimeAt(now)
	}
	if expected {
		// An explicit owner/administrator stop is a legal terminal state, not
		// an incident.
		alert = w.AlertStateHealthy
		s.ReasonCode = "intentional_stop"
	} else if s.State == w.StateUnavailable && (!inGrace || stallEpisode(j.AlertState)) && unavailableStalled(j, now) {
		// A runtime that disappeared after the line was running is not the
		// same as a disabled provider. Latch the incident until a real sample
		// returns; the persisted stop interval survives a manager restart.
		alert = w.AlertStateStalled
	}
	rateActive := (rateDegraded || rateHold) && s.State == w.StateRunning && !expected
	if rateActive {
		// Throughput degradation uses the existing stalled episode, reminders,
		// acknowledgement and escalation machinery. Its diagnostic subtype is
		// kept separately so the stable episode identity does not change.
		alert = w.AlertStateStalled
	}
	if s.State == w.StateResting && alert == w.AlertStateHealthy && !resumeAt.IsZero() && resumeAt.After(now) {
		j.NextPollAt = now.Add(min(max(5*time.Minute, seconds(j.PollIntervalSec)), resumeAt.Sub(now)))
	}
	reason := model.ParseText(s.ReasonCode).Wire()
	latest := reason
	if stallEpisode(j.AlertState) && stallEpisode(alert) {
		// Keep the same notification episode across running/unavailable and
		// resting-overdue transitions instead of resetting its escalation
		// clock. The newest classification is retained separately.
		reason = j.ReasonCode
	} else if alert == w.AlertStateStalled || alert == w.AlertStateRestingOverdue {
		if s.State != w.StateUnavailable {
			reason = string(alert)
		} else if reason == "" {
			reason = "unavailable"
		}
	}
	episodePrior := j.AlertState
	if stallEpisode(episodePrior) && stallEpisode(alert) {
		// overdue and unavailable are diagnostic phases of one stalled chain.
		episodePrior = alert
	}
	if rateActive {
		latest = "throughput_degraded"
		if !stallEpisode(episodePrior) {
			reason = "throughput_degraded"
		}
	}
	episode := model.ParseEpisode(string(episodePrior), string(alert), j.ReasonCode, reason)
	if episode.Changed() {
		if j.IncidentOpenedAt.IsSet() && episode.Recovers() {
			j.CursorChangedAt = w.TimeAt(now)
		}
		j.IncidentKey, j.IncidentOpenedAt = "", w.OptionalTime{}
		j.NotifyCount, j.LastNotifiedAt, j.EscalatedAt = 0, w.OptionalTime{}, w.OptionalTime{}
		j.AckedAt, j.AckUntil, j.AckNote = w.OptionalTime{}, w.OptionalTime{}, ""
		if episode.Opens() {
			j.IncidentSeq++
			// Escalation and notification cadence use the real episode start.
			// StoppedAt is separate display/timer evidence and is never
			// backdated into IncidentOpenedAt.
			j.IncidentOpenedAt = w.TimeAt(now)
			j.IncidentKey = model.ParseIncident(string(j.ID), string(alert), reason, j.IncidentSeq).Wire()
		}
	}
	if latest == "" {
		if episode.Changed() {
			// Recovery and a new incident generation must not inherit the
			// previous episode's diagnostic classification.
			latest = reason
		} else {
			latest = j.LatestReasonCode
			if latest == "" {
				latest = reason
			}
		}
	}
	j.AlertState, j.ReasonCode, j.LatestReasonCode = alert, reason, latest
	return j
}

func stallEpisode(state w.AlertState) bool {
	return state == w.AlertStateStalled || state == w.AlertStateRestingOverdue
}

func unavailableStalled(j w.Job, now time.Time) bool {
	if stallEpisode(j.AlertState) {
		return true
	}
	if !j.StoppedAt.IsSet() {
		return false
	}
	step := time.Duration(j.StepTimeoutSec) * time.Second
	if j.ResumeAt.IsSet() && now.Before(j.ResumeAt.Time().Add(step)) {
		// An unavailable observation before the advertised resume is not a
		// broken chain yet; a late resume still gets the normal step grace.
		return false
	}
	return now.Sub(j.StoppedAt.Time()) >= step
}

func Plan(j w.Job, main, parent string, private bool) Record {
	now := j.UpdatedAt
	route := model.ParseRoute(string(j.SupervisorID), parent, main, private)
	snooze := j.AckUntil.IsSet() && now.Before(j.AckUntil.Time())
	ack := afterOpt(j.AckedAt, j.IncidentOpenedAt) && !j.AckUntil.IsSet()
	handled := model.ParseResponse(ack, afterOpt(j.ApprovedAt, j.IncidentOpenedAt), !j.IncidentOpenedAt.IsSet(), snooze).Handled()
	r := Record{Hidden: route.Hidden(), Target: model.EscalationTarget(route).Wire(), Handled: handled}
	if handled || j.Shadow || !j.Enabled {
		return r
	}
	elapsed := int64(0)
	if j.LastNotifiedAt.IsSet() {
		elapsed = int64(now.Sub(j.LastNotifiedAt.Time()).Seconds())
	}
	r.Notify = model.ParseReminder(j.NotifyCount, elapsed).Due()
	r.Escalate = route.Escalates() && j.NotifyCount > 0 && !j.EscalatedAt.IsSet() && !now.Before(j.IncidentOpenedAt.Time().Add(seconds(j.EscalateAfterSec)))
	return r
}
