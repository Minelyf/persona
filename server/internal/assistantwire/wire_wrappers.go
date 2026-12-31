package assistantwire

import (
	"bytes"
	"encoding/json"
	"time"
)

// OptionalTime is an optional RFC 3339 timestamp on a contract struct. The zero value represents an absent
// timestamp (omitted with omitzero, or marshaled as null when not omitted). Decoding JSON null clears an
// existing value, matching *time.Time semantics without exposing a pointer-to-time field.
type OptionalTime struct {
	t time.Time
}

// OptionalTimeOf wraps t as an OptionalTime. A zero time.Time produces the zero OptionalTime.
func OptionalTimeOf(t time.Time) OptionalTime {
	if t.IsZero() {
		return OptionalTime{}
	}
	return OptionalTime{t: t}
}

// OptionalTimeFromPtr wraps an optional *time.Time as an OptionalTime.
func OptionalTimeFromPtr(p *time.Time) OptionalTime {
	if p == nil {
		return OptionalTime{}
	}
	return OptionalTimeOf(*p)
}

// IsZero reports whether the timestamp is absent.
func (o OptionalTime) IsZero() bool { return o.t.IsZero() }

// Time returns the underlying time.Time (zero when absent).
func (o OptionalTime) Time() time.Time { return o.t }

// Ptr returns a fresh copy pointer to the timestamp, or nil when absent.
func (o OptionalTime) Ptr() *time.Time {
	if o.t.IsZero() {
		return nil
	}
	cp := o.t
	return &cp
}

// UTC returns the underlying timestamp converted to UTC (zero when absent).
func (o OptionalTime) UTC() time.Time {
	if o.t.IsZero() {
		return time.Time{}
	}
	return o.t.UTC()
}

// Equal reports whether o and other represent the same instant (or are both absent).
func (o OptionalTime) Equal(other OptionalTime) bool {
	if o.t.IsZero() && other.t.IsZero() {
		return true
	}
	return o.t.Equal(other.t)
}

// After reports whether o is present and strictly after u.
func (o OptionalTime) After(u time.Time) bool {
	return !o.t.IsZero() && o.t.After(u)
}

// MarshalJSON encodes the timestamp as RFC 3339, or null when zero (omitted when tagged omitzero).
func (o OptionalTime) MarshalJSON() ([]byte, error) {
	if o.t.IsZero() {
		return []byte("null"), nil
	}
	return o.t.MarshalJSON()
}

// UnmarshalJSON decodes an RFC 3339 timestamp or clears the value on JSON null.
func (o *OptionalTime) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*o = OptionalTime{}
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	*o = OptionalTime{t: t}
	return nil
}

// RawPayload is a named raw JSON value wrapper used on contract structs where opaque JSON bytes cross a boundary
// before typed decoding by the owning component. Its JSON encoding is identical to json.RawMessage.
type RawPayload []byte

// MarshalJSON returns p as its raw JSON encoding, or null when empty.
func (p RawPayload) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("null"), nil
	}
	return json.RawMessage(p).MarshalJSON()
}

// UnmarshalJSON copies the raw JSON bytes verbatim, preserving null and presence.
func (p *RawPayload) UnmarshalJSON(data []byte) error {
	return (*json.RawMessage)(p).UnmarshalJSON(data)
}

// Raw returns p as a json.RawMessage without copying.
func (p RawPayload) Raw() json.RawMessage {
	if p == nil {
		return nil
	}
	return json.RawMessage(p)
}

// ReadScopeSelector is the raw read_scopes JSON argument before toolscope validates and binds it.
type ReadScopeSelector []byte

// MarshalJSON returns s as its raw JSON encoding, or null when empty.
func (s ReadScopeSelector) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	return json.RawMessage(s).MarshalJSON()
}

// UnmarshalJSON copies the raw read_scopes JSON bytes verbatim.
func (s *ReadScopeSelector) UnmarshalJSON(data []byte) error {
	return (*json.RawMessage)(s).UnmarshalJSON(data)
}

// Raw returns s as a json.RawMessage without copying.
func (s ReadScopeSelector) Raw() json.RawMessage {
	if s == nil {
		return nil
	}
	return json.RawMessage(s)
}
