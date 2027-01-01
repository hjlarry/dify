package engine

import (
	"errors"
	"slices"
)

// Pause returns control to the dispatcher. SessionID identifies the already
// created form or host-managed operation. Resumption reuses both the
// original node execution and its wait identity.
type Pause struct{ SessionID string }

type PauseReason struct {
	Type         string `json:"TYPE"`
	NodeID       string `json:"node_id"`
	Title        string `json:"node_title"`
	WaitType     string `json:"wait_type,omitempty"`
	SessionID    string `json:"session_id"`
	FrameID      string `json:"-"`
	InvocationID string `json:"-"`
}

func (n Node) canPause() bool {
	return n.Type == "human-input" || n.WaitType != ""
}

func (p Pause) begin(r *run, f *frame, in Invocation, out Result) error {
	if p.SessionID == "" || !in.Node.canPause() || in.SessionID != "" && in.SessionID != p.SessionID || len(out.Writes)+len(out.Outputs) > 0 {
		return errors.New("invalid pause request")
	}
	for _, q := range r.outcome.Reasons {
		if q.SessionID == p.SessionID {
			return errors.New("duplicate pause session")
		}
	}
	// Parallel waits already enabled must all become available, even when
	// worker capacity is one. Defer other ready work until the next run.
	if r.forms == nil {
		r.forms = map[*frame]map[string]bool{}
		for _, ready := range r.ready {
			ids := map[string]bool{}
			for _, id := range ready.schedule.ready {
				if ready.schedule.plan.nodes[id].canPause() {
					ids[id] = true
				}
			}
			r.forms[ready] = ids
		}
	}
	reason := PauseReason{Type: "hitl_required", NodeID: in.Node.ID, Title: in.Node.Title, SessionID: p.SessionID, FrameID: f.id, InvocationID: in.ID}
	if in.Node.WaitType != "" {
		reason.Type, reason.WaitType = "external_wait", in.Node.WaitType
	}
	r.outcome.Reasons = append(r.outcome.Reasons, reason)
	e := in.event(NodeRunPauseRequested)
	e.Status, e.PauseReason, e.Result = Paused, reason, Result{Handle: "source", Inputs: Fields{}, Outputs: Fields{}}
	return r.publish(e)
}

func (r *run) nextFrame() *frame {
	for i, f := range r.ready {
		if r.forms != nil && !r.forms[f][f.schedule.ready[0]] {
			continue
		}
		if i == 0 {
			r.ready[0] = nil
			r.ready = r.ready[1:]
		} else {
			r.ready = slices.Delete(r.ready, i, i+1)
		}
		return f
	}
	return nil
}
