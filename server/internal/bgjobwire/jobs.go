// Package bgjobwire describes read-only background job observations.
//
//persona:layer contract
package bgjobwire

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/wireids"
)

// ProbeKind identifies how the background job manager probes a supervised job.
type ProbeKind string

const (
	ProbeKindBuiltin           ProbeKind = "builtin"
	ProbeKindExtensionRPC      ProbeKind = "extension_rpc"
	ProbeKindExtensionReadTool ProbeKind = "extension_read_tool"
)

// Valid reports whether k is one of the known probe kinds.
func (k ProbeKind) Valid() bool {
	return k == ProbeKindBuiltin || k == ProbeKindExtensionRPC || k == ProbeKindExtensionReadTool
}

// AlertState is the supervisor's health classification for a background job.
type AlertState string

const (
	AlertStateHealthy             AlertState = "healthy"
	AlertStateStalled             AlertState = "stalled"
	AlertStateRestingOverdue      AlertState = "resting_overdue"
	AlertStateWaitingConfirmation AlertState = "waiting_confirmation"
	AlertStatePaused              AlertState = "paused"
	AlertStateFailed              AlertState = "failed"
	AlertStateProbeError          AlertState = "probe_error"
	AlertStateCompleted           AlertState = "completed"
)

// Valid reports whether s is a known AlertState.
func (s AlertState) Valid() bool {
	switch s {
	case AlertStateHealthy, AlertStateStalled, AlertStateRestingOverdue,
		AlertStateWaitingConfirmation, AlertStatePaused, AlertStateFailed,
		AlertStateProbeError, AlertStateCompleted:
		return true
	}
	return false
}

// OptionalTime is a nullable timestamp carried on Job rows and JSON projections.
// The zero value represents SQL NULL / JSON null (and is omitted when tagged omitzero).
type OptionalTime struct {
	t   time.Time
	set bool
}

// TimeAt wraps t as a present OptionalTime.
func TimeAt(t time.Time) OptionalTime { return OptionalTime{t: t, set: true} }

// TimePtr wraps p as an OptionalTime (nil becomes the zero value).
func TimePtr(p *time.Time) OptionalTime {
	if p == nil {
		return OptionalTime{}
	}
	return OptionalTime{t: *p, set: true}
}

// IsSet reports whether o holds a timestamp.
func (o OptionalTime) IsSet() bool { return o.set }

// IsZero reports whether o is unset, which omitzero leaves out of JSON.
func (o OptionalTime) IsZero() bool { return !o.set }

// Time returns the wrapped timestamp (zero time when unset).
func (o OptionalTime) Time() time.Time { return o.t }

// Ptr returns a pointer copy of the wrapped timestamp, or nil when unset.
func (o OptionalTime) Ptr() *time.Time {
	if !o.set {
		return nil
	}
	v := o.t
	return &v
}

// Equal reports whether o is set and represents the same instant as t.
func (o OptionalTime) Equal(t time.Time) bool { return o.set && o.t.Equal(t) }

// Same reports whether o and other are both unset or represent the same instant.
func (o OptionalTime) Same(other OptionalTime) bool {
	if !o.set || !other.set {
		return o.set == other.set
	}
	return o.t.Equal(other.t)
}

// MarshalJSON writes the timestamp in RFC3339Nano, or null when unset.
func (o OptionalTime) MarshalJSON() ([]byte, error) {
	if !o.set {
		return []byte("null"), nil
	}
	return json.Marshal(o.t)
}

// UnmarshalJSON decodes a JSON timestamp string or null into OptionalTime.
func (o *OptionalTime) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*o = OptionalTime{}
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	*o = OptionalTime{t: t, set: true}
	return nil
}

// Value implements driver.Valuer so pgx encodes unset OptionalTime as SQL NULL.
func (o OptionalTime) Value() (driver.Value, error) {
	if !o.set {
		return nil, nil
	}
	return o.t, nil
}

// Scan implements sql.Scanner so pgx decodes SQL NULL and timestamptz columns.
func (o *OptionalTime) Scan(src any) error {
	if src == nil {
		*o = OptionalTime{}
		return nil
	}
	switch v := src.(type) {
	case time.Time:
		*o = OptionalTime{t: v, set: true}
		return nil
	default:
		return fmt.Errorf("bgjobwire.OptionalTime: cannot scan %T", src)
	}
}

type JobState string

const (
	StateUnknown             JobState = "unknown"
	StateUnavailable         JobState = "unavailable"
	StateProbeError          JobState = "probe_error"
	StateRunning             JobState = "running"
	StateResting             JobState = "resting"
	StateWaitingConfirmation JobState = "waiting_confirmation"
	StatePaused              JobState = "paused"
	StateFailed              JobState = "failed"
	StateCompleted           JobState = "completed"
)

type JobSnapshot struct {
	ApprovedAt *time.Time `json:"approved_at,omitempty"`
	JobKey     string     `json:"job_key"`
	State      JobState   `json:"state"`
	ProgressAt *time.Time `json:"progress_at,omitempty"`
	Cursor     string     `json:"cursor,omitempty"`
	Done       *int64     `json:"done,omitempty"`
	Processed  *int64     `json:"processed,omitempty"`
	Total      *int64     `json:"total,omitempty"`
	ResumeAt   *time.Time `json:"resume_at,omitempty"`
	Since      *time.Time `json:"since,omitempty"`
	ReasonCode string     `json:"reason_code,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	ActionHint string     `json:"action_hint,omitempty"`
	// Expected marks a user- or administrator-requested stop. It stays visible
	// as paused state but is not an incident or a broken chain carrier.
	Expected bool `json:"expected,omitempty"`
	// LongRunning is an optional generic declaration that this job is an
	// internal long-running line. The manager may enroll it in supervised-job
	// radar discovery and derive throughput from Processed/Done. It carries no
	// provider-specific meaning.
	LongRunning bool `json:"long_running,omitempty"`
}

type JobID string
type SupervisorID string
type Wake struct {
	JobID       JobID        `json:"job_id"`
	Supervisor  SupervisorID `json:"supervisor"`
	AlertState  string       `json:"alert_state"`
	ReasonCode  string       `json:"reason_code,omitempty"`
	IncidentSeq int          `json:"incident_seq"`
	Reminder    int          `json:"reminder"`
}
type JobsStatusParams struct {
	JobKey string `json:"job_key,omitempty"`
}
type JobsStatusResult struct {
	Jobs []JobSnapshot `json:"jobs"`
}

// UnavailableSnapshot describes a probe whose provider cannot be reached.
// The reason distinguishes an intentional disable from an abnormal stop.
func UnavailableSnapshot(reason string) JobSnapshot {
	return JobSnapshot{State: StateUnavailable, ReasonCode: reason}
}

// CheckedSnapshot accepts the states the job protocol knows and mirrors the
// legacy done counter into processed. invalid is the caller's read error.
func CheckedSnapshot(s JobSnapshot, invalid error) (JobSnapshot, error) {
	switch s.State {
	case StateRunning, StateResting, StatePaused, StateWaitingConfirmation, StateFailed, StateCompleted, StateUnavailable, StateUnknown:
	default:
		return JobSnapshot{}, invalid
	}
	if s.Processed == nil {
		s.Processed = s.Done
	}
	return s, nil
}

type JobHint struct {
	ExtensionID wireids.ExtensionID
	JobKey      string
}
type ProbeSpec struct {
	// Manager-owned recovery reference in the existing job JSON, never a probe argument.
	HealthyRate float64               `json:"healthy_rate,omitempty"`
	Args        wire.MCPToolArguments `json:"probe_args,omitempty"`
	Source      string                `json:"source,omitempty"`
	JobKey      string                `json:"job_key,omitempty"`
	Tool        string                `json:"tool,omitempty"`
}

// Job is the persisted manager projection. Revision guards an observation
// against an acknowledgement or configuration edit during a slow probe.
type Job struct {
	ID                  JobID          `json:"id"`
	SupervisorID        SupervisorID   `json:"supervisor_id"`
	TodoID              wireids.TodoID `json:"todo_id"`
	Title               string         `json:"title"`
	ProbeKind           ProbeKind      `json:"probe_kind"`
	ProbeTarget         string         `json:"probe_target"`
	ProbeSpec           ProbeSpec      `json:"probe_spec"`
	PollIntervalSec     int            `json:"poll_interval_sec"`
	StepTimeoutSec      int            `json:"step_timeout_sec"`
	MaxRestSec          int            `json:"max_rest_sec"`
	EscalateAfterSec    int            `json:"escalate_after_sec"`
	RequireCursorMove   bool           `json:"require_cursor_move"`
	Enabled             bool           `json:"enabled"`
	DedupKey            string         `json:"dedup_key"`
	Shadow              bool           `json:"shadow"`
	IncidentSeq         int            `json:"incident_seq"`
	Revision            int64          `json:"revision"`
	IdleTicks           int            `json:"idle_ticks"`
	ApprovedAt          OptionalTime   `json:"approved_at"`
	ActionHint          string         `json:"action_hint"`
	ObservedState       JobState       `json:"observed_state"`
	AlertState          AlertState     `json:"alert_state"`
	ReasonCode          string         `json:"reason_code"`
	Summary             string         `json:"summary"`
	LastProgressAt      OptionalTime   `json:"last_progress_at"`
	LastCursor          string         `json:"last_cursor"`
	CursorChangedAt     OptionalTime   `json:"cursor_changed_at"`
	ResumeAt            OptionalTime   `json:"resume_at"`
	LastPolledAt        OptionalTime   `json:"last_polled_at"`
	NextPollAt          time.Time      `json:"next_poll_at"`
	ConsecutiveProbeErr int            `json:"consecutive_probe_err"`
	IncidentKey         string         `json:"incident_key"`
	IncidentOpenedAt    OptionalTime   `json:"incident_opened_at"`
	LastNotifiedAt      OptionalTime   `json:"last_notified_at"`
	NotifyCount         int            `json:"notify_count"`
	AckedAt             OptionalTime   `json:"acked_at"`
	AckUntil            OptionalTime   `json:"ack_until"`
	AckNote             string         `json:"ack_note"`
	EscalatedAt         OptionalTime   `json:"escalated_at"`
	CompletedNotifiedAt OptionalTime   `json:"completed_notified_at"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
	StoppedAt           OptionalTime   `json:"stopped_at,omitzero"`
	// ManagementMode is manual for interactive registrations, adopted for an
	// existing row claimed by desired-state reconciliation, and managed for a
	// row the reconciler created. Empty on rows written by older managers.
	ManagementMode string `json:"management_mode,omitempty"`
	// ConfigRevision is the optional desired-source generation supplied by
	// the provider. It is observability metadata, not a poll cursor.
	ConfigRevision string `json:"config_revision,omitempty"`
	// ReconcileSuspended distinguishes a row disabled because its desired
	// source disappeared or history was globally disabled from a deliberate
	// operator disable. Only the former is automatically re-enabled.
	ReconcileSuspended bool `json:"reconcile_suspended,omitempty"`
	// OwnerBinding is an explicit eligible supervisor override. It takes
	// precedence over the managed default and survives ownership reconciliation.
	OwnerBinding string `json:"owner_binding,omitempty"`
	// LatestReasonCode is the newest authoritative diagnostic while ReasonCode
	// stays stable for a latched notification episode.
	LatestReasonCode string `json:"latest_reason_code,omitempty"`
}

// Caller carries the verified conversation and trust verdicts for one tool call.
type Caller struct {
	Session                                                      SupervisorID
	MainSpace, Main, Leader, Background, Guest, Trusted, Tainted bool
}
