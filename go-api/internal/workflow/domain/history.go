package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// StreamEvent is the public frame after the engine's response filter.
// Never publish a raw node chunk, a variable-pool snapshot or a checkpoint.
type StreamEvent struct {
	Sequence int64
	Kind     string
	Body     json.RawMessage
}
type NodeRecord struct {
	ID, Execution, Node, Title, Type, Previous, Status, Error string
	Workflow, App, Trigger, ParentWorkflow, ParentExecution   string
	Index                                                     int
	Inputs, Outputs, Process, Metadata                        json.RawMessage
	Created, Finished                                         time.Time
}
type Variable struct {
	ID   string
	Data json.RawMessage
}

// Changes are acknowledged only after their side effects and visible frames
// are durable in the same database transaction.
type Change struct {
	Initial, Effect bool
	Start, Finish   *NodeRecord
	Variables       []Variable
	Sources         []map[string]any
	Draft           []DraftValue
	Events          []StreamEvent
	Progress        []byte
}
type Completion struct {
	// Publish the last replayable wave in the same transaction as its outcome.
	Changes                        []Change
	PromptTokens, CompletionTokens int64
	Run                            Run
	Events                         []StreamEvent
}

// Position is reloaded by a fresh worker to finish already-open containers
// and preserve node numbers across a pause or interrupted delivery.
type Position struct {
	Answer  string
	Created time.Time
	Creator json.RawMessage
	Index   int
	Open    []NodeRecord
}

// VariableID matches ConversationVariable.storage_id for legacy author ids.
func VariableID(id, name string) string {
	if parsed, err := uuid.Parse(id); err == nil {
		return parsed.String()
	}
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify:conversation-variable:"+name)).String()
}

// StreamState shares one consistent database snapshot with its event cursor.
// Subscribers only need events strictly after Cursor once replay is complete.
// Reply links the persisted message to its public Chatflow stream.
type Reply struct {
	ID, Conversation, Answer, Status, Error string
	Created                                 time.Time
	Metadata                                json.RawMessage
}

type StreamState struct {
	Chat    *Reply
	Run     Run
	Cursor  int64
	Creator json.RawMessage
	Nodes   []SnapshotNode
	Forms   []PendingForm
	Waits   []ExternalWait
}
type SnapshotNode struct {
	NodeRecord
	Details         map[string]any
	Iteration, Loop string
	Elapsed         float64
}

type NodeTrace struct {
	App, Execution string
	Data           map[string]any
}
