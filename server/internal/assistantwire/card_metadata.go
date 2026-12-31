package assistantwire

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/nwverse/persona/server/internal/wireids"
)

const CardMetadataRoute = "GET /api/v1/interactions/metadata"

// CardMetadataKind is the closed interaction kind projected on CardMetadata.
type CardMetadataKind string

const (
	CardMetadataKindQuestion    CardMetadataKind = "question"
	CardMetadataKindPlan        CardMetadataKind = "plan"
	CardMetadataKindPermission  CardMetadataKind = "permission"
	CardMetadataKindScreen      CardMetadataKind = "screen"
	CardMetadataKindElicitation CardMetadataKind = "elicitation"
	CardMetadataKindUnknown     CardMetadataKind = "unknown"
)

// Valid reports whether k is a known CardMetadata kind.
func (k CardMetadataKind) Valid() bool {
	switch k {
	case CardMetadataKindQuestion, CardMetadataKindPlan, CardMetadataKindPermission,
		CardMetadataKindScreen, CardMetadataKindElicitation, CardMetadataKindUnknown:
		return true
	default:
		return false
	}
}

// CardMetadataStatus is the closed lifecycle status projected on CardMetadata.
type CardMetadataStatus string

const (
	CardMetadataStatusPending   CardMetadataStatus = "pending"
	CardMetadataStatusResolved  CardMetadataStatus = "resolved"
	CardMetadataStatusDismissed CardMetadataStatus = "dismissed"
	CardMetadataStatusCancelled CardMetadataStatus = "cancelled"
	CardMetadataStatusExpired   CardMetadataStatus = "expired"
	CardMetadataStatusFailed    CardMetadataStatus = "failed"
	CardMetadataStatusUnknown   CardMetadataStatus = "unknown"
)

// Valid reports whether s is a known CardMetadata status.
func (s CardMetadataStatus) Valid() bool {
	switch s {
	case CardMetadataStatusPending, CardMetadataStatusResolved, CardMetadataStatusDismissed,
		CardMetadataStatusCancelled, CardMetadataStatusExpired, CardMetadataStatusFailed, CardMetadataStatusUnknown:
		return true
	default:
		return false
	}
}

// CardAttemptStatus is the closed delivery/dispatch status of one CardAttempt.
type CardAttemptStatus string

const (
	CardAttemptStatusQueued     CardAttemptStatus = "queued"
	CardAttemptStatusDispatched CardAttemptStatus = "dispatched"
	CardAttemptStatusBuffered   CardAttemptStatus = "buffered"
	CardAttemptStatusHeld       CardAttemptStatus = "held"
	CardAttemptStatusDropped    CardAttemptStatus = "dropped"
	CardAttemptStatusAccepted   CardAttemptStatus = "accepted"
	CardAttemptStatusRefused    CardAttemptStatus = "refused"
	CardAttemptStatusFailed     CardAttemptStatus = "failed"
	CardAttemptStatusUnknown    CardAttemptStatus = "unknown"
)

// Valid reports whether s is a known CardAttempt status.
func (s CardAttemptStatus) Valid() bool {
	switch s {
	case CardAttemptStatusQueued, CardAttemptStatusDispatched, CardAttemptStatusBuffered,
		CardAttemptStatusHeld, CardAttemptStatusDropped, CardAttemptStatusAccepted,
		CardAttemptStatusRefused, CardAttemptStatusFailed, CardAttemptStatusUnknown:
		return true
	default:
		return false
	}
}

// CardMetadata deliberately has no embedded interaction, resolution or open-ended payload.
type CardMetadata struct {
	ID          wireids.InteractionID  `json:"id"`
	Kind        CardMetadataKind       `json:"kind"`
	Status      CardMetadataStatus     `json:"status"`
	TodoID      wireids.TodoID         `json:"todo_id,omitempty"`
	DirectionID wireids.ConversationID `json:"direction_id,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	ResolvedAt  OptionalTime           `json:"resolved_at,omitzero"`
	Attempts    []CardAttempt          `json:"attempts"`
}

// Occurrence separates reused runtime IDs even below PostgreSQL timestamp precision.
func (c CardMetadata) Occurrence() string {
	return InteractionOccurrence(string(c.ID), c.CreatedAt)
}

func InteractionOccurrence(id string, created time.Time) string {
	sum := sha256.Sum256([]byte(id + "\x00" + created.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])
}

type CardAttempt struct {
	At        time.Time         `json:"at"`
	Channel   string            `json:"channel"`
	Status    CardAttemptStatus `json:"status"`
	ErrorCode string            `json:"error_code,omitempty"`
	Devices   int               `json:"devices,omitempty"`
	Kept      int               `json:"kept,omitempty"`
}

type CardMetadataPage struct {
	Interactions []CardMetadata `json:"interactions"`
}

// CardOccurrence is also available on substitute alerts that carry only the card reference.
func (n Notification) CardOccurrence() string {
	if !n.ForCard && n.Interaction != nil && n.Interaction.ID != "" {
		return InteractionOccurrence(n.Interaction.ID, n.Interaction.CreatedAt)
	}
	if n.ForCard && n.CardID != "" && !n.CardCreatedAt.IsZero() {
		return InteractionOccurrence(n.CardID, n.CardCreatedAt)
	}
	return ""
}
