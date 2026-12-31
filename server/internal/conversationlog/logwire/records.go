// Package logwire defines the records shared by durable conversation storage and its readers.
//
//persona:layer contract
package logwire

import (
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

const (
	// MaxItemBytes includes all inline content, including tools and attachments.
	MaxItemBytes = 64 * 1024
	PreviewBytes = 4096
)

// Range covers source positions after From through Through, including empty source lines.
type Range struct {
	From    int `json:"from"`
	Through int `json:"through"`
}

// Item retains a source reference even when its payload is incomplete. The reference
// is the enclosing history's machine/session/generation plus Item.ID, never a local path.
type Item struct {
	Item        proto.Item
	Complete    bool
	SourceBytes int
}

// NavigationItemID is the item_id of a navigation projection row.
type NavigationItemID string

// NavigationRole is the speaker role of one projected navigation row ("user", "assistant", "system").
// Unknown values keep their raw string on round-trips and report Valid() == false.
type NavigationRole string

const (
	NavigationRoleUser      NavigationRole = "user"
	NavigationRoleAssistant NavigationRole = "assistant"
	NavigationRoleSystem    NavigationRole = "system"
)

// Valid reports whether r is one of the known navigation roles.
func (r NavigationRole) Valid() bool {
	switch r {
	case NavigationRoleUser, NavigationRoleAssistant, NavigationRoleSystem:
		return true
	default:
		return false
	}
}

// NavigationKind is the item kind of one projected navigation row (matching proto.Kind* wire words).
// Unknown values keep their raw string on round-trips and report Valid() == false.
type NavigationKind string

const (
	NavigationKindText          NavigationKind = proto.KindText
	NavigationKindThinking      NavigationKind = proto.KindThinking
	NavigationKindToolUse       NavigationKind = proto.KindToolUse
	NavigationKindToolResult    NavigationKind = proto.KindToolResult
	NavigationKindNotice        NavigationKind = proto.KindNotice
	NavigationKindImage         NavigationKind = proto.KindImage
	NavigationKindRecap         NavigationKind = proto.KindRecap
	NavigationKindVisualization NavigationKind = proto.KindVisualization
	NavigationKindFold          NavigationKind = proto.KindFold
)

// Valid reports whether k is one of the known navigation item kinds.
func (k NavigationKind) Valid() bool {
	switch k {
	case NavigationKindText, NavigationKindThinking, NavigationKindToolUse, NavigationKindToolResult,
		NavigationKindNotice, NavigationKindImage, NavigationKindRecap, NavigationKindVisualization, NavigationKindFold:
		return true
	default:
		return false
	}
}

// NavigationHighlightJSON holds the compact JSON highlight classification metadata stored on a NavigationRow.
type NavigationHighlightJSON json.RawMessage

// MarshalJSON encodes the highlight payload as raw JSON (null when empty).
func (h NavigationHighlightJSON) MarshalJSON() ([]byte, error) {
	return json.RawMessage(h).MarshalJSON()
}

// UnmarshalJSON keeps a copy of the highlight payload as raw JSON.
func (h *NavigationHighlightJSON) UnmarshalJSON(data []byte) error {
	return (*json.RawMessage)(h).UnmarshalJSON(data)
}

// NavigationMetaJSON holds the compact JSON preview/answer metadata stored on a NavigationRow.
type NavigationMetaJSON json.RawMessage

// MarshalJSON encodes the metadata payload as raw JSON (null when empty).
func (m NavigationMetaJSON) MarshalJSON() ([]byte, error) {
	return json.RawMessage(m).MarshalJSON()
}

// UnmarshalJSON keeps a copy of the metadata payload as raw JSON.
func (m *NavigationMetaJSON) UnmarshalJSON(data []byte) error {
	return (*json.RawMessage)(m).UnmarshalJSON(data)
}

// NavigationRow is the compact, indexed projection of one stored item for message
// navigation, previews, highlights and lightweight metadata. It never carries the
// full message body: Preview and ReplyExcerpt are bounded excerpts, and Highlight
// and Meta hold compact JSON classification metadata computed when the item was
// written. SafePlain and SafeHighlight record whether the stored row retains the
// fields plain/metadata and highlight/preview readers require; an uncovered or
// unsafe row falls back to the full durable read path.
type NavigationRow struct {
	ID                NavigationItemID
	Seq               int
	Position          int
	Role              NavigationRole
	Kind              NavigationKind
	TS                time.Time
	SourceFingerprint string
	UserInput         bool
	TurnMarker        string
	Preview           string
	ReplyExcerpt      string
	Compact           bool
	BeforeCompact     bool
	SafePlain         bool
	SafeHighlight     bool
	Highlight         NavigationHighlightJSON
	Meta              NavigationMetaJSON
}

// Segment is a physical source's immutable position in a logical conversation.
// FrozenEnd counts source lines, including lines without normalized items.
type Segment struct {
	Launcher       string `json:"launcher,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	ID             string `json:"id"`
	Ordinal        int    `json:"ordinal"`
	MachineID      string `json:"machine_id"`
	SessionID      string `json:"session_id"`
	Engine         string `json:"engine"`
	SourceHistory  string `json:"source_history"`
	SourceRevision int64  `json:"source_revision"`
	Offset         int    `json:"offset"`
	FrozenEnd      *int   `json:"frozen_end,omitempty"`
	State          string `json:"state"`
	ClosePending   bool   `json:"close_pending,omitempty"`
}

// ItemID preserves first-segment IDs and scopes later ones to their source.
func (s Segment) ItemID(id string) string {
	if s.Ordinal == 1 || id == "" {
		return id
	}
	return proto.SegmentItemID(s.ID, id)
}

// SourceItemID resolves a public item ID for a metadata lookup on this segment.
func (s Segment) SourceItemID(id string) (string, bool) {
	segment, source, scoped := proto.ParseSegmentItemID(id)
	if s.Ordinal <= 1 {
		return id, !scoped
	}
	return source, scoped && segment == s.ID && s.ItemID(source) == id
}
