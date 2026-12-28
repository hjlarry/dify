package engine

import (
	"context"
	"errors"
)

// A frame interleaves direct replies and containers in activation order.
// Container frames are opened in input order, independently of when a
// worker finishes. Only the first unfinished reply is visible.
type replyOrder struct {
	entries                 []*replyEntry
	closed, failed, waiting bool
}
type replyEntry struct {
	events                  []Event
	children                []*replyOrder
	closed, failed, waiting bool
}

func (o *replyOrder) add() *replyEntry {
	entry := &replyEntry{}
	o.entries = append(o.entries, entry)
	return entry
}

func (s *ResponseStream) openReplyFrame(e Event) (*responseFrame, error) {
	if s.frames[e.FrameID] != nil || s.plan == nil {
		return nil, errors.New("unexpected response frame")
	}
	p := s.plan
	order := &s.order
	if e.FrameID != "root" {
		parent := s.frames[e.ParentFrameID]
		if parent == nil {
			return nil, nil
		}
		entry := parent.containers[e.ContainerInvocationID]
		if entry == nil {
			return nil, nil
		}
		p = parent.gates.plan.nodes[e.ContainerID].child
		if p == nil {
			return nil, errors.New("missing container response graph")
		}
		order = &replyOrder{}
		entry.children = append(entry.children, order)
		entry.waiting = false
	}
	if e.RootID != p.root {
		return nil, errors.New("invalid response frame entry")
	}
	f := newResponseFrame(e.FrameID, p)
	f.order = order
	f.containers = map[string]*replyEntry{}
	f.finished = map[string]bool{}
	s.frames[e.FrameID] = f
	f.activate(Edge{}, Unknown)
	return f, nil
}

func (p *Plan) hasReplies() bool {
	if len(p.responses) > 0 {
		return true
	}
	for _, node := range p.nodes {
		if node.child != nil && node.child.hasReplies() {
			return true
		}
	}
	return false
}

func (s *ResponseStream) discard(order *replyOrder) {
	for _, entry := range order.entries {
		for _, child := range entry.children {
			s.discard(child)
		}
		for _, event := range entry.events {
			s.buffered -= chunkSize(event)
		}
	}
	order.entries = nil
}

func chunkSize(e Event) int {
	n := len(e.Chunk.Text) + len(e.InvocationID) + len(e.FrameID) + 256
	for _, key := range e.Chunk.Selector {
		n += len(key)
	}
	return n
}

func (s *ResponseStream) deliver(ctx context.Context, slot *replyEntry, e Event) error {
	slot.events = append(slot.events, e)
	s.buffered += chunkSize(e)
	if err := s.drain(ctx, &s.order); err != nil {
		return err
	}
	if s.buffered > s.MaxBufferBytes {
		return ErrResponseBuffer
	}
	return nil
}

func (s *ResponseStream) drain(ctx context.Context, o *replyOrder) error {
	for len(o.entries) > 0 {
		if o.waiting && !o.closed {
			return nil
		}
		entry := o.entries[0]
		for len(entry.children) > 0 {
			if entry.waiting && !entry.closed {
				return nil
			}
			child := entry.children[0]
			if err := s.drain(ctx, child); err != nil {
				return err
			}
			if !child.closed || len(child.entries) > 0 {
				return nil
			}
			entry.children[0] = nil
			entry.children = entry.children[1:]
			entry.waiting = child.failed
		}
		for len(entry.events) > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			event := entry.events[0]
			entry.events[0] = Event{}
			entry.events = entry.events[1:]
			s.buffered -= chunkSize(event)
			s.sequence++
			event.Sequence = s.sequence
			if err := s.output(ctx, event); err != nil {
				return err
			}
		}
		entry.events = nil
		if !entry.closed {
			return nil
		}
		o.entries[0] = nil
		o.entries = o.entries[1:]
		o.waiting = entry.failed
	}
	return nil
}
