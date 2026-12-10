package protocol

import "encoding/json"

const MaxRunEventBatch = 128
const MaxRunEventBatchBytes = 512 << 10

type RunEvent struct {
	Sequence int64  `json:"sequence"`
	Time     string `json:"time"`
	Type     string `json:"type"`
	Stream   string `json:"stream,omitempty"`
	Message  string `json:"message,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Data     string `json:"data,omitempty"`
	// Step names the step that logged the event, when the runner says.
	Step string `json:"step,omitempty"`
	// Group names the parallel group of a branch's events.
	Group string `json:"group,omitempty"`
	// Iteration is the time round of a loop step's events, from 1.
	Iteration int `json:"iteration,omitempty"`
}
type RunEventBatch struct {
	Events []json.RawMessage `json:"events"`
}
type RunEventPage struct {
	Cursor int64             `json:"cursor"`
	Events []json.RawMessage `json:"events"`
}
