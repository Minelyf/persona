package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ErrMessageTooLarge reports a message rejected for exceeding the size cap.
var ErrMessageTooLarge = errors.New("message too large")

// ErrUIDValidityChanged reports that a mailbox's UIDVALIDITY no longer matches
// the caller-supplied generation, so cached UIDs may refer to different mail.
var ErrUIDValidityChanged = errors.New("mail: mailbox was renumbered")

// ErrUnexpectedFetchResponse reports an IMAP metadata probe that returned
// unexpected literal data exceeding the probe safety bound.
var ErrUnexpectedFetchResponse = errors.New("mail: unexpected literal in message size probe")

// ErrListTooLarge reports a message list rejected before JSON encoding.
var ErrListTooLarge = errors.New("mail: list response too large")

// ListTooLargeError describes a message list rejected before JSON encoding
// because one row or the whole page exceeds its encoded byte budget.
type ListTooLargeError struct {
	Size  int64 // encoded bytes measured before JSON encoding
	Limit int64
	Row   bool // true when a single row exceeded the per-row budget
}

func (e *ListTooLargeError) Error() string {
	unit := "list response"
	if e.Row {
		unit = "list row"
	}
	return fmt.Sprintf("%s: %s is %d bytes, the limit is %d", ErrListTooLarge, unit, e.Size, e.Limit)
}

func (e *ListTooLargeError) Unwrap() error { return ErrListTooLarge }

func (*ListTooLargeError) Code() string    { return "mail_list_too_large" }
func (*ListTooLargeError) HTTPStatus() int { return http.StatusRequestEntityTooLarge }

// ErrMissingFetchUID reports an IMAP FETCH response that omitted requested UIDs.
var ErrMissingFetchUID = errors.New("mail: fetch response missing requested messages")

// MissingFetchUIDError describes an IMAP FETCH response that omitted one or
// more requested UIDs.
type MissingFetchUIDError struct {
	Missing int
}

func (e *MissingFetchUIDError) Error() string {
	return fmt.Sprintf("%s: %d requested messages missing", ErrMissingFetchUID, e.Missing)
}

func (e *MissingFetchUIDError) Unwrap() error { return ErrMissingFetchUID }

// ErrResponseTooLarge reports an IMAP server response rejected for exceeding
// the connection's cumulative read byte budget.
var ErrResponseTooLarge = errors.New("mail: imap response exceeded byte budget")

// ResponseTooLargeError describes an IMAP response rejected for exceeding the
// connection's cumulative read byte budget before it could be decoded.
type ResponseTooLargeError struct{}

func (*ResponseTooLargeError) Error() string { return ErrResponseTooLarge.Error() }

func (*ResponseTooLargeError) Unwrap() error { return ErrResponseTooLarge }

func (*ResponseTooLargeError) Code() string    { return "mail_response_too_large" }
func (*ResponseTooLargeError) HTTPStatus() int { return http.StatusRequestEntityTooLarge }

// UIDValidityError describes an operation refused because the selected
// mailbox's UIDVALIDITY did not match the caller's expected value.
type UIDValidityError struct {
	Mailbox  string
	Expected uint32
	Actual   uint32
}

func (e *UIDValidityError) Error() string {
	if e.Expected != 0 || e.Actual != 0 {
		return fmt.Sprintf("%s (expected uid_validity %d, got %d)", ErrUIDValidityChanged, e.Expected, e.Actual)
	}
	return ErrUIDValidityChanged.Error()
}

func (e *UIDValidityError) Unwrap() error { return ErrUIDValidityChanged }

func (*UIDValidityError) Code() string { return "mail_uid_validity_changed" }

func (*UIDValidityError) HTTPStatus() int { return http.StatusConflict }

// FlagChange is an optional boolean flag update in SetFlagsRequest.
// Its zero value (FlagUnchanged) leaves the flag as is and is omitted on the wire.
type FlagChange uint8

const (
	FlagUnchanged FlagChange = iota
	FlagSet
	FlagClear
)

// Valid reports whether f is one of the defined FlagChange states.
func (f FlagChange) Valid() bool {
	return f == FlagUnchanged || f == FlagSet || f == FlagClear
}

// IsZero reports whether f is FlagUnchanged, which omitzero leaves out of the JSON.
func (f FlagChange) IsZero() bool { return f == FlagUnchanged }

// Value returns the target boolean and true when f requests a change.
func (f FlagChange) Value() (bool, bool) {
	switch f {
	case FlagSet:
		return true, true
	case FlagClear:
		return false, true
	default:
		return false, false
	}
}

// MarshalJSON encodes FlagSet/FlagClear as JSON true/false and FlagUnchanged as null.
func (f FlagChange) MarshalJSON() ([]byte, error) {
	switch f {
	case FlagUnchanged:
		return []byte("null"), nil
	case FlagSet:
		return []byte("true"), nil
	case FlagClear:
		return []byte("false"), nil
	default:
		return nil, fmt.Errorf("mail: invalid FlagChange %d", f)
	}
}

// UnmarshalJSON decodes JSON true/false or null into FlagChange.
func (f *FlagChange) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*f = FlagUnchanged
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	if b {
		*f = FlagSet
	} else {
		*f = FlagClear
	}
	return nil
}

// SetFlagsRequest updates the seen/flagged flags of one message, optionally
// pinning the mailbox generation with UIDValidity.
type SetFlagsRequest struct {
	Mailbox     string     `json:"mailbox"`
	Seen        FlagChange `json:"seen,omitzero"`
	Flagged     FlagChange `json:"flagged,omitzero"`
	UIDValidity uint32     `json:"uid_validity,omitempty"`
}

// MessageTooLargeError describes a message rejected for exceeding a byte limit.
type MessageTooLargeError struct {
	Size  int64 // reported or observed byte size; 0 when unknown
	Limit int64
}

func (e *MessageTooLargeError) Error() string {
	if e.Size > 0 {
		return fmt.Sprintf("%s: %d bytes, the limit is %d", ErrMessageTooLarge, e.Size, e.Limit)
	}
	return fmt.Sprintf("%s: exceeds limit of %d bytes", ErrMessageTooLarge, e.Limit)
}

func (e *MessageTooLargeError) Unwrap() error { return ErrMessageTooLarge }

func (*MessageTooLargeError) Code() string { return "mail_message_too_large" }

func (*MessageTooLargeError) HTTPStatus() int { return http.StatusRequestEntityTooLarge }

// IMAPLimits combines session rotation, idle checks and paging budgets.
type IMAPLimits struct {
	MaxAge                   time.Duration
	IdleTimeout              time.Duration
	ProbeAfter               time.Duration
	ProbeWait                time.Duration
	Scan                     LocalScan
	Fetch                    PageFetch
	MaxMessageBytes          int64 // 0 uses default MaxMessageBytes
	MaxListHeaderBytes       int64 // 0 uses default list header cap
	MaxListSectionDrainBytes int64 // 0 uses default list section drain cap
}

// LocalScan bounds one page of a local header search.
type LocalScan struct {
	Batch  int // envelopes per FETCH: small, since one batch of old mail can take seconds (NetEase 163)
	Budget int // messages looked at per page
	// Time is how long a page may search, counted from the start of its IMAP work (SELECT and the server's own
	// search included), so the matches can still be fetched inside the operation timeout.
	Time time.Duration
}

// PageFetch bounds the summary fetch of one page.
type PageFetch struct {
	Batch   int           // summaries per FETCH
	Reserve time.Duration // no further batch once the operation has less than this left
}
