package engine

import (
	"context"
	"errors"
	"slices"
	"time"
)

type EventKind string

const (
	NodeRunLoopStarted        EventKind = "NodeRunLoopStarted"
	NodeRunLoopNext           EventKind = "NodeRunLoopNext"
	NodeRunLoopSucceeded      EventKind = "NodeRunLoopSucceeded"
	NodeRunLoopFailed         EventKind = "NodeRunLoopFailed"
	NodeRunIterationStarted   EventKind = "NodeRunIterationStarted"
	NodeRunIterationNext      EventKind = "NodeRunIterationNext"
	NodeRunIterationSucceeded EventKind = "NodeRunIterationSucceeded"
	NodeRunIterationFailed    EventKind = "NodeRunIterationFailed"
	GraphRunPartialSucceeded  EventKind = "GraphRunPartialSucceeded"
	NodeRunRetry              EventKind = "NodeRunRetry"
	NodeRunException          EventKind = "NodeRunException"
	GraphRunPaused            EventKind = "GraphRunPaused"
	NodeRunPauseRequested     EventKind = "NodeRunPauseRequested"
	GraphRunStarted           EventKind = "GraphRunStarted"
	GraphRunSucceeded         EventKind = "GraphRunSucceeded"
	GraphRunFailed            EventKind = "GraphRunFailed"
	GraphRunAborted           EventKind = "GraphRunAborted"
	FrameStarted              EventKind = "FrameStarted"
	FrameFinished             EventKind = "FrameFinished"
	FrameVariablesUpdated     EventKind = "FrameVariablesUpdated"
	NodeRunStarted            EventKind = "NodeRunStarted"
	NodeRunAgentLog           EventKind = "NodeRunAgentLog"
	NodeRunReasoningChunk     EventKind = "NodeRunReasoningChunk"
	NodeRunStreamChunk        EventKind = "NodeRunStreamChunk"
	NodeRunVariableUpdated    EventKind = "NodeRunVariableUpdated"
	NodeRunSucceeded          EventKind = "NodeRunSucceeded"
	NodeRunFailed             EventKind = "NodeRunFailed"
	GraphEdgeTaken            EventKind = "GraphEdgeTaken"
	GraphEdgeSkipped          EventKind = "GraphEdgeSkipped"
)

type Status string

const (
	Paused           Status = "paused"
	Succeeded        Status = "succeeded"
	PartialSucceeded Status = "partial-succeeded"
	Exception        Status = "exception"
	Failed           Status = "failed"
	Aborted          Status = "aborted"
)

type Fields = map[string]any

type Usage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Total      int64 `json:"total_tokens"`
}

func (u *Usage) add(v Usage) {
	u.Prompt += v.Prompt
	u.Completion += v.Completion
	if v.Total == 0 {
		v.Total = v.Prompt + v.Completion
	}
	u.Total += v.Total
}

type Chunk struct {
	// AgentLog is a separate live event on the same acknowledged channel.
	// It never becomes response text or enters the reply checkpoint.
	AgentLog  Fields `json:"-"`
	Reasoning bool   `json:",omitempty"`
	Selector  Selector
	Text      string
	Final     bool
}

type Result struct {
	Await                              FrameRequest `json:"-"`
	Inputs, Process, Outputs, Metadata Fields
	// ExceptionMetadata opts individual diagnostics into recovered failures.
	// A failure policy otherwise replaces the original execution metadata.
	ExceptionMetadata Fields `json:"-"`
	// Sources are side-channel references for the host. They are not
	// prompt variables, node outputs or public stream fields.
	Sources []Fields `json:"-"`
	// Order carries the original output order when it affects rendering.
	Order       []string
	SegmentEnds []int
	Writes      []Write
	Handle      string
	Usage       Usage
}

type NodeError struct {
	Type, Message string
	// An interrupted external effect with no known result must not be
	// repeated just because a workflow enables node retries.
	Uncertain bool
}

func (e *NodeError) Error() string { return e.Message }

type Outcome struct {
	// Checkpoint is private. Only the owner that stores the result receives it.
	Checkpoint  []byte `json:"-"`
	Reasons     []PauseReason
	Elapsed     time.Duration
	RunID       string
	Status      Status
	Outputs     Fields
	OutputOrder []string `json:"-"`
	Usage       Usage
	// Steps is the root frame count reported to Dify. TotalSteps charges
	// every dispatched attempt, including private nested work.
	Steps, TotalSteps, Exceptions int
	Error                         string
}

// Event is the internal run stream. It includes private frame writes that
// must pass through response filtering before any public client sees them.
type Event struct {
	PauseReason PauseReason
	SourceID    string
	// Graphon 0.10's node event schema defaults node_version to "1" even
	// when the executor selected by Dify uses a later configuration version.
	ExecutorVersion                                        string
	ParentFrameID, ContainerInvocationID                   string
	Index                                                  int
	Hidden                                                 bool
	Kind                                                   EventKind
	Sequence                                               int64
	RunID, FrameID, RootID, ContainerID                    string
	InvocationID, NodeID, NodeType, NodeVersion, NodeTitle string
	Attempt, RetryIndex                                    int
	Reason, Error, ErrorType                               string
	Status                                                 Status
	Edge                                                   Edge
	Chunk                                                  Chunk
	AgentLog                                               Fields
	Writes                                                 []Write
	Result                                                 Result
	Outcome                                                Outcome
}

func (e Event) Terminal() bool {
	switch e.Kind {
	case GraphRunPaused, GraphRunSucceeded, GraphRunFailed, GraphRunAborted, GraphRunPartialSucceeded:
		return true
	}
	return false
}

// Sink is synchronous. A durable consumer acknowledges each event before the
// dispatcher accepts the next one. Client disconnects are handled by the host.
type Sink func(context.Context, Event) error

func copyFields(m Fields) Fields {
	if m == nil {
		return nil
	}
	return duplicate(m).(Fields)
}
func copyWrites(list []Write) []Write {
	out := slices.Clone(list)
	for i := range out {
		out[i].Selector = slices.Clone(out[i].Selector)
	}
	return out
}
func (r Result) copy() Result {
	r.Inputs = copyFields(r.Inputs)
	r.Outputs = copyFields(r.Outputs)
	r.Process = copyFields(r.Process)
	r.Metadata = copyFields(r.Metadata)
	r.ExceptionMetadata = copyFields(r.ExceptionMetadata)
	r.Sources = slices.Clone(r.Sources)
	for i := range r.Sources {
		r.Sources[i] = copyFields(r.Sources[i])
	}
	r.Order = slices.Clone(r.Order)
	r.SegmentEnds = slices.Clone(r.SegmentEnds)
	r.Writes = copyWrites(r.Writes)
	return r
}

func (e Event) copy() Event {
	e.Chunk.Selector = slices.Clone(e.Chunk.Selector)
	e.AgentLog = copyFields(e.AgentLog)
	e.Writes = copyWrites(e.Writes)
	e.Result = e.Result.copy()
	e.Outcome.Outputs = copyFields(e.Outcome.Outputs)
	e.Outcome.OutputOrder = slices.Clone(e.Outcome.OutputOrder)
	e.Outcome.Checkpoint = nil
	e.Outcome.Reasons = slices.Clone(e.Outcome.Reasons)
	return e
}

func nodeError(err error) *NodeError {
	var typed *NodeError
	if errors.As(err, &typed) {
		return typed
	}
	return &NodeError{Type: "NodeExecutionError", Message: err.Error()}
}
