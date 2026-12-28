package engine

import (
	"context"
)

type savedStream struct {
	Sequence int64
	Order    savedOrder
}

type savedOrder struct {
	Frame                   string
	Entries                 []savedEntry
	Closed, Failed, Waiting bool
	Sources                 map[string]savedSource
	Executions              map[string]string
}
type savedEntry struct {
	Reply, Container        string
	Index                   int
	Closed, Failed, Waiting bool
	Children                []savedOrder
	Chunks                  []savedChunk
}
type savedChunk struct {
	Frame, Node, Type, Version, Invocation string
	Attempt                                int
	Chunk                                  Chunk
}
type savedSource struct {
	Remaining       int
	Started, Closed bool
	History         string
	Pending         []savedPart
}

type savedPart struct {
	ID      string
	Attempt int
	Text    string
	Final   bool
}

func (s *ResponseStream) snapshot() *savedStream {
	frames := map[*replyOrder]*responseFrame{}
	for _, f := range s.frames {
		frames[f.order] = f
	}
	return &savedStream{Sequence: s.sequence, Order: s.order.save(frames)}
}

func (o *replyOrder) save(frames map[*replyOrder]*responseFrame) savedOrder {
	a := savedOrder{Closed: o.closed, Failed: o.failed, Waiting: o.waiting}
	replies := map[*replyEntry]reply{}
	containers := map[*replyEntry]string{}
	if f := frames[o]; f != nil {
		a.Frame, a.Executions, a.Sources = f.id, f.executions, map[string]savedSource{}
		for _, q := range f.sessions {
			replies[q.slot] = q
		}
		for key, e := range f.containers {
			containers[e] = key
		}
		for k, src := range f.refs {
			v := savedSource{Remaining: src.remaining, Started: src.started, Closed: src.closed, History: src.history.String()}
			for _, p := range src.pending {
				v.Pending = append(v.Pending, savedPart{ID: p.id, Attempt: p.attempt, Text: p.text, Final: p.final})
			}
			a.Sources[k] = v
		}
	}
	for _, e := range o.entries {
		q := replies[e]
		x := savedEntry{Closed: e.closed, Failed: e.failed, Waiting: e.waiting, Container: containers[e], Reply: q.id, Index: q.index}
		for _, event := range e.events {
			x.Chunks = append(x.Chunks, savedChunk{Frame: event.FrameID, Node: event.NodeID, Type: event.NodeType, Version: event.ExecutorVersion, Invocation: event.InvocationID, Attempt: event.Attempt, Chunk: event.Chunk})
		}
		for _, child := range e.children {
			x.Children = append(x.Children, child.save(frames))
		}
		a.Entries = append(a.Entries, x)
	}
	return a
}

func (s *ResponseStream) restore(snapshot *savedStream, frames map[string]*frame, runID string) error {
	if snapshot.Sequence < 0 || snapshot.Order.Frame != "root" || snapshot.Order.Closed {
		return ErrCheckpoint
	}
	s.runID, s.sequence = runID, snapshot.Sequence
	if s.output == nil {
		s.output = func(context.Context, Event) error { return nil }
	}
	return s.restoreOrder(&s.order, snapshot.Order, frames, 0)
}

// Rebuild reachability from the exact edge decisions, without emitting text.
// The snapshot only needs cursors and unconsumed text. Values remain in the
// corresponding frame's private pool.
func restoreReplyFrame(state *frame, o *replyOrder) (*responseFrame, map[string]bool, error) {
	p := state.schedule.plan
	f := newResponseFrame(state.id, p)
	f.finished, f.containers, f.order = map[string]bool{}, map[string]*replyEntry{}, o
	for id, n := range state.schedule.nodes {
		if n.stage == finished {
			f.finished[id] = true
		}
	}
	if err := f.update(state.pool.OrderedEntries()); err != nil {
		return nil, nil, err
	}
	reachable := map[string]bool{}
	advance := func(edge Edge, decision EdgeState) {
		for _, id := range f.gates.advance(edge, decision) {
			reachable[id] = true
		}
	}
	advance(Edge{}, Unknown)
	for _, edge := range p.edges {
		if d := state.schedule.edges[edge.ID]; d == Taken || d == Skipped {
			advance(edge, d)
		}
	}
	return f, reachable, nil
}

func (s *ResponseStream) restoreOrder(o *replyOrder, a savedOrder, frames map[string]*frame, depth int) error {
	if depth > 128 {
		return ErrCheckpoint
	}
	o.closed, o.failed, o.waiting = a.Closed, a.Failed, a.Waiting
	var f *responseFrame
	var reachable map[string]bool
	if a.Frame != "" {
		state := frames[a.Frame]
		if state == nil || state.hidden || s.frames[a.Frame] != nil || a.Closed {
			return ErrCheckpoint
		}
		var err error
		f, reachable, err = restoreReplyFrame(state, o)
		if err != nil {
			return err
		}
		s.frames[a.Frame] = f
		for id, key := range a.Executions {
			if _, ok := f.gates.plan.nodes[id]; !ok || key == "" {
				return ErrCheckpoint
			}
			f.executions[id] = key
		}
		if err = s.restoreSources(f, a.Sources); err != nil {
			return err
		}
	} else if !a.Closed {
		return ErrCheckpoint
	}
	for _, x := range a.Entries {
		slot := o.add()
		slot.closed, slot.failed, slot.waiting = x.Closed, x.Failed, x.Waiting
		if x.Reply != "" {
			if f == nil || !reachable[x.Reply] || x.Closed || x.Container != "" || x.Index < 0 || x.Index > len(f.gates.plan.nodes[x.Reply].template) {
				return ErrCheckpoint
			}
			delete(reachable, x.Reply)
			f.sessions = append(f.sessions, reply{slot: slot, id: x.Reply, index: x.Index})
		}
		if x.Container != "" {
			if f == nil || x.Closed || f.containers[x.Container] != nil {
				return ErrCheckpoint
			}
			f.containers[x.Container] = slot
		}
		for _, c := range x.Chunks {
			if c.Frame == "" || c.Node == "" || c.Invocation == "" || len(c.Chunk.Selector) < 2 || c.Chunk.Selector[0] != c.Node || c.Attempt < 1 {
				return ErrCheckpoint
			}
			e := Event{Kind: NodeRunStreamChunk, RunID: s.runID, FrameID: c.Frame, NodeID: c.Node, NodeType: c.Type, NodeVersion: "1", ExecutorVersion: c.Version, InvocationID: c.Invocation, Attempt: c.Attempt, Chunk: c.Chunk}
			if c.Chunk.Reasoning {
				if len(c.Chunk.Selector) != 2 || c.Chunk.Selector[1] != "reasoning_content" {
					return ErrCheckpoint
				}
				e.Kind = NodeRunReasoningChunk
			}
			s.buffered += chunkSize(e)
			if s.buffered > s.MaxBufferBytes {
				return ErrResponseBuffer
			}
			slot.events = append(slot.events, e)
		}
		for _, saved := range x.Children {
			child := &replyOrder{}
			if err := s.restoreOrder(child, saved, frames, depth+1); err != nil {
				return err
			}
			slot.children = append(slot.children, child)
		}
	}
	return nil
}

func (s *ResponseStream) restoreSources(f *responseFrame, sources map[string]savedSource) error {
	for key := range f.refs {
		if _, ok := sources[key]; !ok {
			delete(f.refs, key)
		}
	}
	for k, v := range sources {
		src := f.refs[k]
		if src == nil || v.Remaining < 1 || v.Remaining > src.remaining || !v.Started && (v.Closed || len(v.Pending) > 0 || v.History != "") {
			return ErrCheckpoint
		}
		src.remaining, src.started, src.closed = v.Remaining, v.Started, v.Closed
		src.history.WriteString(v.History)
		s.buffered += len(v.History)
		for i, p := range v.Pending {
			if p.Attempt < 1 || p.Final && i != len(v.Pending)-1 {
				return ErrCheckpoint
			}
			part := textPart{id: p.ID, attempt: p.Attempt, text: p.Text, final: p.Final}
			src.pending = append(src.pending, part)
			s.buffered += part.size()
		}
		if s.buffered > s.MaxBufferBytes {
			return ErrResponseBuffer
		}
	}
	return nil
}
