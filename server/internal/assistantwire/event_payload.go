package assistantwire

// SystemEventID identifies one retained event.
type SystemEventID string

// ExpandEventInput identifies one retained event and an optional byte offset.
type ExpandEventInput struct {
	ID     SystemEventID `json:"id"`
	Offset int           `json:"offset,omitempty"`
}

// SystemEventStatus is the short status label displayed on a retained system event summary.
type SystemEventStatus string

// SystemEvent is the text and metadata needed for a retained event summary.
type SystemEvent struct {
	Key          string
	Title        string
	Source       string
	Status       SystemEventStatus
	Link         string
	Payload      string
	Excerpt      string
	ExcerptBytes int
}
