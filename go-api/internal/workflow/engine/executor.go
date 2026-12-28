package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

type Key struct{ Type, Version string }
type Registry map[Key]Executor
type Executor func(ctx context.Context, call Invocation, emit Emit) (Result, error)
type Emit func(Chunk) error

// FramePosition describes a parent container. Node is immutable and Index
// is the item/step number, independent of worker completion order.
type FramePosition struct {
	Node         Node
	InvocationID string
	Index        int
}

type Invocation struct {
	path               []FramePosition
	RunID, FrameID, ID string
	SessionID          string
	Node               Node
	Attempt, Depth     int
	Variables          Reader
}

// Path returns the outermost-first container lineage, including workflow tools.
func (in Invocation) Path() []FramePosition { return slices.Clone(in.path) }

func (f *frame) path() []FramePosition {
	var path []FramePosition
	for ; f.parent != nil; f = f.parent {
		path = append(path, FramePosition{Node: f.caller.Node, InvocationID: f.caller.ID, Index: f.index})
	}
	slices.Reverse(path)
	return path
}

// Reader deliberately has no mutation methods. Executors return writes to
// the single owner of traversal state instead of changing shared variables.
type Reader interface {
	Get(Selector) (Value, bool)
	Require(Selector, Kind) (Value, error)
	Variable(Selector) (Write, bool)
	ByPrefix(string) Fields
	OrderedEntries() []Write
	Fork(...string) *Pool
	Render(string) Parts
}
type view struct{ Reader }

func (in Invocation) event(kind EventKind) Event {
	return Event{Kind: kind, FrameID: in.FrameID, InvocationID: in.ID, NodeID: in.Node.ID, NodeTitle: in.Node.Title, NodeType: in.Node.Type, NodeVersion: "1", ExecutorVersion: in.Node.Version, Attempt: in.Attempt, RetryIndex: in.Attempt - 1}
}

type message struct {
	call   Invocation
	result Result
	err    error
	chunk  Chunk
	ack    chan error
}

// Workers send at most one outstanding chunk per synchronous emitter. The
// unbuffered handoff and acknowledgement bound memory even for a slow sink.
func execute(ctx context.Context, in Invocation, fn Executor, events chan<- message) {
	emit := func(chunk Chunk) error {
		if len(chunk.Selector) < 2 || chunk.Selector[0] != in.Node.ID {
			return ErrSelector
		}
		if chunk.AgentLog != nil {
			if in.Node.Type != "agent" || len(chunk.Selector) != 2 || chunk.Selector[1] != "agent_log" || chunk.Reasoning || chunk.Text != "" || chunk.Final {
				return ErrSelector
			}
			chunk.AgentLog = copyFields(chunk.AgentLog)
		}
		if chunk.Reasoning && (len(chunk.Selector) != 2 || chunk.Selector[1] != "reasoning_content") {
			return ErrSelector
		}
		chunk.Selector = slices.Clone(chunk.Selector)
		ack := make(chan error, 1)
		select {
		case events <- message{call: in, chunk: chunk, ack: ack}:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
		select {
		case err := <-ack:
			return err
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	out, err := invoke(ctx, in, fn, emit)
	select {
	case events <- message{call: in, result: out, err: err}:
	case <-ctx.Done():
	}
}

func invoke(ctx context.Context, in Invocation, fn Executor, emit Emit) (out Result, err error) {
	defer func() {
		if recover() != nil {
			out = Result{}
			err = &NodeError{Type: "ExecutorPanic", Message: "node executor panicked"}
		}
	}()
	if fn == nil {
		return Result{}, fmt.Errorf("no executor for %s version %s", in.Node.Type, in.Node.Version)
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	out, err = fn(ctx, in, emit)
	if out.Handle == "" && (in.Node.Execution != Branch || in.Node.failure.strategy == failBranch) {
		out.Handle = "source"
	}
	if out.Usage.Prompt < 0 || out.Usage.Completion < 0 || out.Usage.Total < 0 {
		return Result{}, errors.New("negative token usage")
	}
	return out, err
}
