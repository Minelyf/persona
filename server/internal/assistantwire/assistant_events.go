package assistantwire

import (
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// The assistant's own WebSocket events for the core families (typed core plan P7, #15397): to-dos, directions, a
// re-answered card and an assistant chat's view. Fields go in the alphabetical order of their JSON names, so the bytes
// are those of the map[string]any the assistant sent before. task_plan and assistant_feed have theirs in
// task_plan.go and feed.go.

// ChangedEventType names a notice that a list changed, which the apps reload; it carries nothing else.
type ChangedEventType string

const (
	TodosChanged          ChangedEventType = "todos"
	DirectionsChanged     ChangedEventType = "directions"
	AssistantPagesChanged ChangedEventType = "assistant_pages"
)

// ChangedEvent tells the apps to reload the list its type names.
type ChangedEvent struct {
	Type ChangedEventType `json:"type"`
}

// InteractionReansweredEventType names the event for a card whose answer the owner changed.
type InteractionReansweredEventType string

const InteractionReanswered InteractionReansweredEventType = "interaction_reanswered"

// InteractionReansweredEvent says the owner changed a card's answer ("Change answer"), and to what.
type InteractionReansweredEvent struct {
	ID         wireids.InteractionID          `json:"id"`
	Resolution proto.Resolution               `json:"resolution"`
	Type       InteractionReansweredEventType `json:"type"`
}

// AssistantViewEventType names the event for an assistant chat's rich view.
type AssistantViewEventType string

const AssistantViewChanged AssistantViewEventType = "assistant_view"

// AssistantViewEvent carries a conversation's new or changed view to the apps watching it.
type AssistantViewEvent struct {
	Conversation wireids.ConversationID `json:"conversation"`
	Type         AssistantViewEventType `json:"type"`
	View         wire.AssistantView     `json:"view"`
}

// Event is an assistant notification published to apps through the kernel.
type Event interface {
	EventType() string
}

type SavedPromptsEventType string

const SavedPromptsChanged SavedPromptsEventType = "assistant_saved_prompts"

type SavedPromptsEvent struct {
	Type SavedPromptsEventType `json:"type"`
}

func (e SavedPromptsEvent) EventType() string { return string(e.Type) }

type SavedAgentSearchesEventType string

const SavedAgentSearchesChanged SavedAgentSearchesEventType = "saved_agent_searches"

type SavedAgentSearchesEvent struct {
	Revision string                      `json:"revision"`
	Type     SavedAgentSearchesEventType `json:"type"`
}

func (e SavedAgentSearchesEvent) EventType() string { return string(e.Type) }

type StarredEventType string

const StarredChanged StarredEventType = "assistant_starred"

type StarredEvent struct {
	Type StarredEventType `json:"type"`
}

func (e StarredEvent) EventType() string { return string(e.Type) }

// MessageReactionsEventType names the event broadcast when a conversation's message reactions change.
type MessageReactionsEventType string

const MessageReactionsChanged MessageReactionsEventType = "assistant_message_reactions"

// ReactionMachineID and ReactionSessionID alias the canonical wire IDs for MessageReactionsEvent callers.
type (
	ReactionMachineID = wireids.MachineID
	ReactionSessionID = wireids.SessionID
)

// MessageReactionsEvent notifies subscribers that message reactions changed on one conversation history.
type MessageReactionsEvent struct {
	History   string                    `json:"history"`
	MachineID ReactionMachineID         `json:"machine_id"`
	Revision  int64                     `json:"revision"`
	SessionID ReactionSessionID         `json:"session_id"`
	Type      MessageReactionsEventType `json:"type"`
}

func (e MessageReactionsEvent) EventType() string { return string(e.Type) }
