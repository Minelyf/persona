package assistantwire

import "encoding/json"

// OptionalDepth preserves an omitted edit, a JSON null and an explicit string.
type OptionalDepth struct {
	present bool
	value   *string
}

func (d *OptionalDepth) UnmarshalJSON(raw []byte) error {
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if value != nil {
		if err := ValidateDepth(*value); err != nil {
			return err
		}
	}
	*d = OptionalDepth{present: true, value: value}
	return nil
}

func (d OptionalDepth) MarshalJSON() ([]byte, error) { return json.Marshal(d.value) }

// Edit maps explicit null to a clear and leaves omitted fields untouched.
func (d OptionalDepth) Edit() *string {
	if !d.present {
		return nil
	}
	var depth string
	if d.value != nil {
		depth = *d.value
	}
	return &depth
}

// TodoUpdatePatch is one optional JSON field of todo_update, preserving presence including explicit null.
type TodoUpdatePatch []byte

// UnmarshalJSON preserves the field's raw JSON, including null.
func (p *TodoUpdatePatch) UnmarshalJSON(raw []byte) error {
	*p = append((*p)[:0], raw...)
	return nil
}

// MarshalJSON writes the preserved JSON back; an unset value is null.
func (p TodoUpdatePatch) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("null"), nil
	}
	return []byte(p), nil
}

// Raw returns p as a json.RawMessage without copying.
func (p TodoUpdatePatch) Raw() json.RawMessage {
	if p == nil {
		return nil
	}
	return json.RawMessage(p)
}

// TodoUpdateFields preserves presence, including explicit nulls, for todo_update.
// The manager adds the separate outward reply receipt to these fields.
type TodoUpdateFields struct {
	ID                  TaskID          `json:"id"`
	AskValid            TodoUpdatePatch `json:"ask_valid"`
	AskSuperseded       TodoUpdatePatch `json:"ask_superseded"`
	AskUnknown          TodoUpdatePatch `json:"ask_unknown"`
	Title               TodoUpdatePatch `json:"title"`
	Notes               TodoUpdatePatch `json:"notes"`
	Due                 TodoUpdatePatch `json:"due"`
	Remind              TodoUpdatePatch `json:"remind"`
	Depth               OptionalDepth   `json:"depth,omitzero"`
	Priority            TodoUpdatePatch `json:"priority"`
	Project             TodoUpdatePatch `json:"project"`
	Audience            TodoUpdatePatch `json:"audience"`
	DirectionID         TodoUpdatePatch `json:"direction_id"`
	ConversationID      TodoUpdatePatch `json:"conversation_id"`
	WaitingKind         TodoUpdatePatch `json:"waiting_kind"`
	WaitingOn           TodoUpdatePatch `json:"waiting_on"`
	ItemType            TodoUpdatePatch `json:"item_type"`
	PartOf              TodoUpdatePatch `json:"part_of"`
	After               TodoUpdatePatch `json:"after"`
	TransferSupervision bool            `json:"transfer_supervision"`
}

// SourceCheck reports whether the invocation must use the isolated review path.
func (a *TodoUpdateFields) SourceCheck() bool {
	return a.AskValid != nil || a.AskUnknown != nil || a.AskSuperseded != nil
}
