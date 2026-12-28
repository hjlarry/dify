package engine

import (
	"errors"
	"fmt"
)

// Subworkflow is supplied by a host that has authorized and loaded the
// exact source version. The source has its own pool, registry and namespace.
// Project is a pure output conversion. It must not perform I/O.
type Subworkflow struct {
	SourceID  string
	Plan      *Plan
	Variables *Pool
	Registry  Registry
	MaxDepth  int
	Project   func(outputs Fields, order []string) (Result, []Chunk, error)
}

type subworkflowRun struct {
	request Subworkflow
	caller  Invocation
	out     Result
}

func (s Subworkflow) begin(r *run, f *frame, in Invocation, out Result) error {
	if in.Depth >= s.MaxDepth {
		return r.fail(f, in, out, &NodeError{Type: "ValueError", Message: fmt.Sprintf("Max workflow call depth %d reached.", s.MaxDepth)})
	}
	if s.SourceID == "" || s.Plan == nil || s.Variables == nil || s.Registry == nil || s.Project == nil || s.Variables == f.pool {
		return r.fail(f, in, out, errors.New("invalid nested workflow source"))
	}
	child := &frame{
		id: in.ID + ":workflow-tool", source: s.SourceID, parent: f, caller: in,
		group: &subworkflowRun{request: s, caller: in, out: out},
		pool:  s.Variables.Fork(s.Plan.Namespaces()...), registry: s.Registry, schedule: newSchedule(s.Plan),
	}
	return r.open(child)
}

func (s *subworkflowRun) allowsWrite(bool) bool { return false }

func (s *subworkflowRun) accept(r *run, child *frame) error {
	in, f := s.caller, child.parent
	s.out.Usage.add(child.usage)
	if child.failure != nil {
		return r.fail(f, in, s.out, child.failure)
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	result, chunks, err := s.request.Project(child.outputs, child.outputOrder)
	if err != nil {
		return r.fail(f, in, s.out, err)
	}
	for _, chunk := range chunks {
		if len(chunk.Selector) < 2 || chunk.Selector[0] != in.Node.ID {
			return ErrSelector
		}
		e := in.event(NodeRunStreamChunk)
		e.Chunk = chunk
		if err := r.publish(e); err != nil {
			return err
		}
	}
	s.out.Outputs, s.out.Order = result.Outputs, result.Order
	return r.resume(f, in, s.out)
}
