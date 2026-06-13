package agent

import "github.com/alaninnovates/maia/internal/agent/state"

// StreamEventType enumerates the kinds of events emitted by Agent.Stream.
type StreamEventType string

const (
	// StreamEventContent is emitted for each text delta from the model.
	StreamEventContent StreamEventType = "content"

	// StreamEventDone is emitted when a single model response is complete
	// (but the agent may continue with more model calls if tool calls follow).
	StreamEventDone StreamEventType = "done"

	// StreamEventFinal is emitted once when the entire agent run is complete.
	// The State field contains the final state.
	StreamEventFinal StreamEventType = "final"

	// StreamEventError is emitted when an error occurs.
	StreamEventError StreamEventType = "error"
)

// StreamEvent is one event in the agent's streaming output.
type StreamEvent struct {
	// Type is the kind of event.
	Type StreamEventType `json:"type"`

	// Delta is the partial text content for StreamEventContent events.
	Delta string `json:"delta,omitempty"`

	// State is the final agent state for StreamEventFinal events.
	State state.State `json:"state,omitempty"`

	// Err is the error for StreamEventError events.
	Err error `json:"-"`
}
