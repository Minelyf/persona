package devicewire

import (
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// Usage task outcomes (#33440) are the read-only task-dimension projection of
// the same machine_usage source the usage pages read. The contract is
// usage-contract.md v1.1 in the dispatch scratch directory; this file is the
// wire shape. Token counts reuse UsageTokens' JSON names (in/cache_write/
// cache_read/out/req) so the web page maps nothing.

// UsageRequestID is a stable same-request identifier safe to expose; empty when
// the source only has an aggregated bucket (no request identity).
type UsageRequestID string

// UsageTaskWindow is the resolved half-open window the answer covers.
type UsageTaskWindow struct {
	Days int    `json:"days"`
	Zone string `json:"zone"`
	From string `json:"from"` // RFC3339 UTC
	To   string `json:"to"`   // RFC3339 UTC
}

// UsageTaskFilters echoes the filters applied.
type UsageTaskFilters struct {
	MachineID  wireids.MachineID `json:"machine_id,omitempty"`
	Model      string            `json:"model,omitempty"`
	Agent      string            `json:"agent,omitempty"`
	ProjectKey string            `json:"project_key,omitempty"`
}

// UsageTokenType is a reconciled token partition kind on the wire ("in", "cache_read", "cache_write", "out").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageTokenType string

const (
	UsageTokenTypeIn         UsageTokenType = "in"
	UsageTokenTypeCacheRead  UsageTokenType = "cache_read"
	UsageTokenTypeCacheWrite UsageTokenType = "cache_write"
	UsageTokenTypeOut        UsageTokenType = "out"
)

// Valid reports whether t is one of the known reconciled token partition kinds.
func (t UsageTokenType) Valid() bool {
	switch t {
	case UsageTokenTypeIn, UsageTokenTypeCacheRead, UsageTokenTypeCacheWrite, UsageTokenTypeOut:
		return true
	default:
		return false
	}
}

// UsageTaskType classifies a task in the usage outcomes wire projection ("unknown" until classified).
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageTaskType string

const (
	UsageTaskTypeUnknown UsageTaskType = "unknown"
)

// Valid reports whether t is a known UsageTaskType.
func (t UsageTaskType) Valid() bool {
	return t == UsageTaskTypeUnknown
}

// UsageTaskStatus classifies whether a task had an in-window delivery ("delivered" or "open").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageTaskStatus string

const (
	UsageTaskStatusOpen      UsageTaskStatus = "open"
	UsageTaskStatusDelivered UsageTaskStatus = "delivered"
)

// Valid reports whether s is a known UsageTaskStatus.
func (s UsageTaskStatus) Valid() bool {
	return s == UsageTaskStatusOpen || s == UsageTaskStatusDelivered
}

// UsageAcceptanceState classifies the durable first-review acceptance state ("open", "accepted", "rework").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageAcceptanceState string

const (
	UsageAcceptanceOpen     UsageAcceptanceState = "open"
	UsageAcceptanceAccepted UsageAcceptanceState = "accepted"
	UsageAcceptanceRework   UsageAcceptanceState = "rework"
)

// Valid reports whether s is a known UsageAcceptanceState.
func (s UsageAcceptanceState) Valid() bool {
	switch s {
	case UsageAcceptanceOpen, UsageAcceptanceAccepted, UsageAcceptanceRework:
		return true
	default:
		return false
	}
}

// UsageAttemptPhase classifies an attempt's phase in the task detail view ("initial").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageAttemptPhase string

const (
	UsageAttemptPhaseInitial UsageAttemptPhase = "initial"
)

// Valid reports whether p is a known UsageAttemptPhase.
func (p UsageAttemptPhase) Valid() bool {
	return p == UsageAttemptPhaseInitial
}

// UsageTaskEventKind classifies one durable task outcome event on the wire.
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageTaskEventKind string

const (
	UsageTaskEventRetry         UsageTaskEventKind = "retry"
	UsageTaskEventUpgrade       UsageTaskEventKind = "upgrade"
	UsageTaskEventHandoff       UsageTaskEventKind = "handoff"
	UsageTaskEventAcceptance    UsageTaskEventKind = "acceptance"
	UsageTaskEventQualityRework UsageTaskEventKind = "quality_rework"
	UsageTaskEventDecision      UsageTaskEventKind = "decision"
)

// Valid reports whether k is a known UsageTaskEventKind.
func (k UsageTaskEventKind) Valid() bool {
	switch k {
	case UsageTaskEventRetry, UsageTaskEventUpgrade, UsageTaskEventHandoff,
		UsageTaskEventAcceptance, UsageTaskEventQualityRework, UsageTaskEventDecision:
		return true
	default:
		return false
	}
}

// UsageTaskEventDetail holds the allowlisted non-sensitive event detail attributes.
// Using a named type preserves the exact JSON object wire shape while keeping the
// contract field off raw map[string]any.
type UsageTaskEventDetail map[string]any

// UsageCoverageGapKind classifies a source coverage gap kind.
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageCoverageGapKind string

const (
	UsageCoverageGapServedModelMissing UsageCoverageGapKind = "served_model_missing"
)

// Valid reports whether k is a known UsageCoverageGapKind.
func (k UsageCoverageGapKind) Valid() bool {
	return k == UsageCoverageGapServedModelMissing
}

// UsageCoverageGapStatus classifies a source coverage gap status ("known_missing" or "unknown").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type UsageCoverageGapStatus string

const (
	UsageCoverageGapKnownMissing UsageCoverageGapStatus = "known_missing"
	UsageCoverageGapUnknown      UsageCoverageGapStatus = "unknown"
)

// Valid reports whether s is a known UsageCoverageGapStatus.
func (s UsageCoverageGapStatus) Valid() bool {
	return s == UsageCoverageGapKnownMissing || s == UsageCoverageGapUnknown
}

// UsageTokenPartition is one token kind's source/attributed/unattributed split.
type UsageTokenPartition struct {
	TokenType    UsageTokenType `json:"token_type"`
	SourceTotal  int64          `json:"source_total"`
	Attributed   int64          `json:"attributed"`
	Unattributed int64          `json:"unattributed"`
	Diff         int64          `json:"diff"`
}

// UsageReasonPartition aggregates one unattributed reason.
type UsageReasonPartition struct {
	Reason   string      `json:"reason"`
	Requests int         `json:"requests"`
	Tokens   UsageTokens `json:"tokens"`
}

// UsageTaskReconciliation proves attributed + unattributed == source total.
type UsageTaskReconciliation struct {
	Reconciled          bool                   `json:"reconciled"`
	ByTokenType         []UsageTokenPartition  `json:"by_token_type"`
	UnattributedReasons []UsageReasonPartition `json:"unattributed_reasons"`
	DuplicatesRemoved   int                    `json:"duplicates_removed"`
	DuplicateSources    []string               `json:"duplicate_sources,omitempty"`
}

// UsageRate is a fraction with its numerator/denominator; Value is null when
// the denominator is zero.
type UsageRate struct {
	Value       *float64 `json:"value"`
	Numerator   int      `json:"numerator"`
	Denominator int      `json:"denominator"`
}

// UsageTaskRates are the window-level layered outcome rates.
type UsageTaskRates struct {
	FirstPassRate         UsageRate `json:"first_pass_rate"`
	ReworkRate            UsageRate `json:"rework_rate"`
	UpgradeResolutionRate UsageRate `json:"upgrade_resolution_rate"`
	RouteFulfillmentRate  UsageRate `json:"route_fulfillment_rate"`
	CacheHitRate          UsageRate `json:"cache_hit_rate"`
	// DurationP50/P95 are nearest-rank percentiles of created→delivered task
	// durations in seconds over tasks with a real duration; null when none.
	DurationP50Seconds   *int64 `json:"duration_p50_seconds"`
	DurationP95Seconds   *int64 `json:"duration_p95_seconds"`
	DurationSampleCount  int    `json:"duration_sample_count"`
	RouteUnknownRequests int    `json:"route_unknown_requests"`
	// WaitReliability is null until the wait slice ships independent evidence.
	WaitReliability any `json:"wait_reliability"`
}

// UsageTaskModel is one model dimension inside a task. ReportedModel is the
// Agent/transcript-reported bucket name (the same key the usage page shows); it
// is not proof of the model the gateway actually served. ServedModel/ServedEffort
// are null without same-request evidence, never inferred from ReportedModel.
type UsageTaskModel struct {
	ReportedModel   string      `json:"reported_model,omitempty"`
	RequestedModel  *string     `json:"requested_model"`
	RequestedEffort *string     `json:"requested_effort"`
	ServedModel     *string     `json:"served_model"`
	ServedEffort    *string     `json:"served_effort"`
	Evidence        string      `json:"evidence"`
	Requests        int         `json:"requests"`
	Tokens          UsageTokens `json:"tokens"`
}

// UsageTaskOutcome counts the task's delivery events. Upgrade/handoff counts
// are per independent quality hand-off (rework_escalated success events),
// never message-delivery handoff_taken events.
type UsageTaskOutcome struct {
	// Review-derived fields use tri-state/pointers so missing ledger evidence serializes
	// as JSON null; a present ledger with zero verdicts serializes as 0.
	FirstPass      proto.OptionalBool `json:"first_pass"`
	QualityReworks *int               `json:"quality_reworks"`
	// Retries is null until a durable same-route retry source exists;
	// lifecycle reopens are not retries.
	Retries *int `json:"retries"`
	// Upgrades/Handoffs both count executed quality-model hand-offs; the
	// escalation ladder is the only persisted quality hand-off source.
	Upgrades int `json:"upgrades"`
	Handoffs int `json:"handoffs"`
	// UpgradeConcluded is the number of hand-offs with a unique first
	// re-verification review; UpgradeFirstPassed counts those whose first
	// review was accepted. Unresolved/ambiguous hand-offs are excluded from
	// the rate denominator and counted separately.
	UpgradeConcluded   int                  `json:"upgrade_concluded"`
	UpgradeFirstPassed int                  `json:"upgrade_first_passed"`
	UpgradeUnresolved  int                  `json:"upgrade_unresolved"`
	AcceptanceState    UsageAcceptanceState `json:"acceptance_state"`
	AcceptanceCount    *int                 `json:"acceptance_count"`
}

// UsageTaskMissingFields counts missing evidence fields for one task.
type UsageTaskMissingFields struct {
	ServedModel    int `json:"served_model"`
	ServedEffort   int `json:"served_effort"`
	Classification int `json:"classification"`
	Acceptance     int `json:"acceptance"`
	ParentLink     int `json:"parent_link"`
	Cache          int `json:"cache"`
	Cost           int `json:"cost"`
}

// UsageTask is one row of the task outcomes list and the detail's task block.
type UsageTask struct {
	TodoID            wireids.TodoID         `json:"todo_id"`
	Title             string                 `json:"title"`
	ProjectKey        string                 `json:"project_key,omitempty"`
	ProjectName       string                 `json:"project_name,omitempty"`
	TaskType          UsageTaskType          `json:"task_type"`
	Complexity        string                 `json:"complexity"`
	Nature            string                 `json:"nature"`
	Status            UsageTaskStatus        `json:"status"`             // delivered | open (lifecycle done_at, not acceptance)
	FirstDeliveredAt  *string                `json:"first_delivered_at"` // null without a delivery review; never inferred from done_at
	DispatchedAt      string                 `json:"dispatched_at,omitempty"`
	DurationSeconds   *int64                 `json:"duration_seconds"`
	ActiveDurationSec *int64                 `json:"active_duration_seconds"` // null until wait-excluded active time is sourced
	ParentTodoID      *wireids.TodoID        `json:"parent_todo_id"`
	ChildTodoIDs      []wireids.TodoID       `json:"child_todo_ids"`
	Attempts          int                    `json:"attempts"`
	Requests          int                    `json:"requests"`
	Tokens            UsageTokens            `json:"tokens"`
	FamilyTokens      UsageTokens            `json:"family_tokens"`
	EstimatedCost     *float64               `json:"estimated_cost"`
	CostCurrency      *string                `json:"cost_currency"`
	Models            []UsageTaskModel       `json:"models"`
	Outcome           UsageTaskOutcome       `json:"outcome"`
	MissingFields     UsageTaskMissingFields `json:"missing_fields"`
}

// UsageTaskOutcomes is GET /api/v1/usage/task-outcomes body.
type UsageTaskOutcomes struct {
	SchemaVersion  int                     `json:"schema_version"`
	Window         UsageTaskWindow         `json:"window"`
	CutoffAt       string                  `json:"cutoff_at"`
	GeneratedAt    string                  `json:"generated_at"`
	Filters        UsageTaskFilters        `json:"filters"`
	Reconciliation UsageTaskReconciliation `json:"reconciliation"`
	Totals         UsageTaskOutcomeTotals  `json:"totals"`
	Rates          UsageTaskRates          `json:"rates"`
	Tasks          []UsageTask             `json:"tasks"`
	OpenTasks      []UsageTask             `json:"open_tasks"`
	NextCursor     *string                 `json:"next_cursor"`
}

// UsageTaskOutcomeTotals are list totals.
type UsageTaskOutcomeTotals struct {
	Tasks            int         `json:"tasks"`
	Delivered        int         `json:"delivered"`
	Open             int         `json:"open"`
	AttributedTokens UsageTokens `json:"attributed_tokens"`
	EstimatedCost    *float64    `json:"estimated_cost"`
	CostCurrency     *string     `json:"cost_currency"`
}

// UsageTaskOutcomesReply wraps the list answer.
type UsageTaskOutcomesReply struct {
	Usage UsageTaskOutcomes `json:"usage"`
}

// UsageAttempt is one attempt/run projection in the detail view. Internal ids
// and action keys are intentionally absent (contract v1.1 §8.6).
type UsageAttempt struct {
	Ordinal   int               `json:"ordinal"`
	Phase     UsageAttemptPhase `json:"phase"`
	StartedAt string            `json:"started_at"`
	EndedAt   string            `json:"ended_at,omitempty"`
	Machine   UsageMachineRef   `json:"machine"`
	Requests  int               `json:"requests"`
	Tokens    UsageTokens       `json:"tokens"`
	// ReportedModel is the dominant Agent-reported model among this attempt's
	// attributed usage rows. It is evidence of the name the agent reported,
	// never proof of the model the gateway served; Served stays null without a
	// same-request receipt.
	ReportedModel string           `json:"reported_model,omitempty"`
	Requested     UsageModelEffort `json:"requested"`
	Served        UsageServed      `json:"served"`
	Result        string           `json:"result,omitempty"`
	UpgradeFrom   string           `json:"upgrade_from,omitempty"`
	UpgradeTo     string           `json:"upgrade_to,omitempty"`
}

// UsageMachineRef is the safe machine display reference.
type UsageMachineRef struct {
	ID   wireids.MachineID `json:"id"`
	Name string            `json:"name,omitempty"`
}

// UsageModelEffort is a requested target; null fields when no request target
// evidence is available.
type UsageModelEffort struct {
	Model  *string `json:"model"`
	Effort *string `json:"effort"`
}

// UsageServed is the proven served model/effort; null fields when unproven.
type UsageServed struct {
	Model    *string `json:"model"`
	Effort   *string `json:"effort"`
	Evidence string  `json:"evidence"`
}

// UsageRequest is one request-level evidence row in the detail view. Only the
// safe request id and source name leave the manager.
type UsageRequest struct {
	RequestID       UsageRequestID     `json:"request_id"`
	Source          string             `json:"source"`
	AttemptOrdinal  int                `json:"attempt_ordinal"`
	StartedAt       string             `json:"started_at"`
	EndedAt         string             `json:"ended_at,omitempty"`
	Tokens          UsageTokens        `json:"tokens"`
	Cache           UsageCacheEvidence `json:"cache"`
	RequestedModel  *string            `json:"requested_model"`
	RequestedEffort *string            `json:"requested_effort"`
	ServedModel     *string            `json:"served_model"`
	ServedEffort    *string            `json:"served_effort"`
	Evidence        string             `json:"evidence"`
	Attribution     string             `json:"attribution"`
}

// UsageCacheEvidence carries cache fields only when known.
type UsageCacheEvidence struct {
	ReadTokens        int64 `json:"read_tokens"`
	WriteTokens       int64 `json:"write_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens"`
	DenominatorKnown  bool  `json:"denominator_known"`
}

// UsageTaskEvent is one durable task event relevant to outcomes.
type UsageTaskEvent struct {
	At     string               `json:"at"`
	Kind   UsageTaskEventKind   `json:"kind"`
	Detail UsageTaskEventDetail `json:"detail,omitempty"`
}

// UsageDispatchAdvice is one real routing recommendation derived from
// model_routing: a shadow/inactive candidate the policy would have chosen next
// to the active dispatch that actually ran. It is evidence-only and never
// fabricated: rows without a same-task pairing are omitted.
type UsageDispatchAdvice struct {
	At             string             `json:"at"`
	Mode           string             `json:"mode"` // "shadow" | "live" | "active"
	Tier           string             `json:"tier,omitempty"`
	SuggestedModel string             `json:"suggested_model,omitempty"`
	ActualModel    string             `json:"actual_model,omitempty"`
	Reason         string             `json:"reason,omitempty"` // safe summary, at most 160 runes
	Matched        proto.OptionalBool `json:"matched,omitzero"` // whether suggestion equalled actual at the paired moment
}

// UsageTaskDetail is GET /api/v1/usage/task-outcomes/detail body.
type UsageTaskDetail struct {
	SchemaVersion int                    `json:"schema_version"`
	TodoID        wireids.TodoID         `json:"todo_id"`
	CutoffAt      string                 `json:"cutoff_at"`
	Task          UsageTask              `json:"task"`
	Attempts      []UsageAttempt         `json:"attempts"`
	Requests      []UsageRequest         `json:"requests"`
	Events        []UsageTaskEvent       `json:"events"`
	Advice        []UsageDispatchAdvice  `json:"advice,omitempty"`
	MissingFields UsageTaskMissingFields `json:"missing_fields"`
	Page          UsagePage              `json:"page"`
}

// UsagePage is opaque cursor pagination for request rows.
type UsagePage struct {
	Limit      int     `json:"limit"`
	NextCursor *string `json:"next_cursor"`
}

// UsageTaskDetailReply wraps the detail answer.
type UsageTaskDetailReply struct {
	Usage UsageTaskDetail `json:"usage"`
}

// UsageCoverageGap is one source coverage gap.
type UsageCoverageGap struct {
	Source            string                 `json:"source"`
	Kind              UsageCoverageGapKind   `json:"kind"`
	Machine           UsageMachineRef        `json:"machine"`
	ObservedRequests  *int                   `json:"observed_requests"`
	EstimatedRequests *int                   `json:"estimated_requests"`
	EstimateBasis     string                 `json:"estimate_basis,omitempty"`
	TokensObserved    *UsageTokens           `json:"tokens_observed"`
	TokensEstimated   *UsageTokens           `json:"tokens_estimated"`
	Status            UsageCoverageGapStatus `json:"status"` // known_missing | unknown
	Samples           []UsageGapSample       `json:"samples,omitempty"`
}

// UsageGapSample is a safe sample reference.
type UsageGapSample struct {
	RequestID UsageRequestID `json:"request_id,omitempty"`
	Source    string         `json:"source,omitempty"`
	StartedAt string         `json:"started_at,omitempty"`
	Note      string         `json:"note,omitempty"`
}

// UsageMissingRate is one field's missing rate.
type UsageMissingRate struct {
	Field    string   `json:"field"`
	Expected int      `json:"expected"`
	Missing  int      `json:"missing"`
	Rate     *float64 `json:"rate"`
}

// UsageCoverageGaps is GET /api/v1/usage/coverage-gaps body.
type UsageCoverageGaps struct {
	SchemaVersion     int                `json:"schema_version"`
	Window            UsageTaskWindow    `json:"window"`
	CutoffAt          string             `json:"cutoff_at"`
	Gaps              []UsageCoverageGap `json:"gaps"`
	FieldMissingRates []UsageMissingRate `json:"field_missing_rates"`
}

// UsageCoverageGapsReply wraps the coverage answer.
type UsageCoverageGapsReply struct {
	Usage UsageCoverageGaps `json:"usage"`
}
