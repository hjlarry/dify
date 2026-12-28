package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
)

var ErrResponseBuffer = errors.New("response stream buffer capacity exceeded")

// ResponseStream projects the private event stream onto ordered, visible
// text chunks. Use one per run, on the dispatcher. The sink never receives
// model inputs, frame writes, skipped replies or unrelated node events.
type ResponseStream struct {
	order          replyOrder
	MaxBufferBytes int
	plan           *Plan
	output         Sink
	runID          string
	sequence       int64
	buffered       int
	frames         map[string]*responseFrame
}

func NewResponseStream(plan *Plan, output Sink) *ResponseStream {
	return &ResponseStream{MaxBufferBytes: 16 << 20, plan: plan, output: output, frames: map[string]*responseFrame{}}
}

type responseFrame struct {
	order      *replyOrder
	containers map[string]*replyEntry
	finished   map[string]bool
	id         string
	gates      *reachability
	values     *Pool
	sessions   []reply
	refs       map[string]*sourceStream
	prefixes   map[[2]string]bool
	executions map[string]string
}

type reply struct {
	slot  *replyEntry
	id    string
	index int
}

type sourceStream struct {
	remaining       int
	started, closed bool
	pending         []textPart
	history         strings.Builder
}

type textPart struct {
	id      string
	attempt int
	text    string
	final   bool
}

func (p textPart) size() int { return len(p.text) + len(p.id) + 64 }
func streamKey(path Selector) string {
	encoded, _ := json.Marshal(path)
	return string(encoded)
}

func newResponseFrame(id string, p *Plan) *responseFrame {
	f := &responseFrame{id: id, gates: newReachability(p), values: NewPool(), refs: map[string]*sourceStream{}, prefixes: map[[2]string]bool{}, executions: map[string]string{}}
	for _, node := range p.responses {
		if f.gates.skipped(node) {
			continue
		}
		for _, path := range p.nodes[node].selectors {
			if len(path) < 2 {
				continue
			}
			f.prefixes[[2]string(path)] = true
			k := streamKey(path)
			if src := f.refs[k]; src != nil {
				src.remaining++
			} else {
				f.refs[k] = &sourceStream{remaining: 1}
			}
		}
	}
	return f
}

func (f *responseFrame) update(writes []Write) error {
	var selected []Write
	for _, w := range writes {
		if len(w.Selector) == 2 && f.prefixes[[2]string(w.Selector)] {
			selected = append(selected, w)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	_, err := f.values.Apply(selected...)
	return err
}

func (f *responseFrame) activate(edge Edge, state EdgeState) {
	for _, id := range f.gates.advance(edge, state) {
		f.sessions = append(f.sessions, reply{id: id, slot: f.order.add()})
	}
}

// Observe consumes only the snapshot and decisions on this ordered stream.
// A slow observer cannot see a later write through the live variable pool.
func (s *ResponseStream) Observe(ctx context.Context, e Event) error {
	if s.runID == "" {
		s.runID = e.RunID
	}
	if s.runID != e.RunID {
		return errors.New("unrelated workflow stream")
	}
	if e.Terminal() {
		clear(s.frames)
		s.order = replyOrder{}
		s.buffered = 0
		return nil
	}
	f := s.frames[e.FrameID]
	if e.Hidden {
		return nil
	}
	if e.Kind == FrameStarted && (e.Reason != "resumption" || f == nil) {
		var err error
		f, err = s.openReplyFrame(e)
		if err != nil {
			return err
		}
	}
	if f == nil {
		return nil
	}
	switch e.Kind {
	case FrameStarted, FrameVariablesUpdated:
		if err := f.update(e.Writes); err != nil {
			return err
		}
	case NodeRunStarted:
		f.executions[e.NodeID] = e.InvocationID
		if child := f.gates.plan.nodes[e.NodeID].child; child != nil && child.hasReplies() {
			f.order.waiting = false
			f.containers[e.InvocationID] = f.order.add()
		}
		return nil
	case NodeRunSucceeded, NodeRunException, NodeRunFailed, NodeRunRetry:
		if entry := f.containers[e.InvocationID]; entry != nil {
			entry.closed = true
			entry.failed = e.Kind == NodeRunFailed
			if entry.failed || e.Kind == NodeRunRetry {
				for _, child := range entry.children {
					s.discard(child)
					child.closed = true
				}
			}
			delete(f.containers, e.InvocationID)
		}
		if e.Kind != NodeRunRetry {
			f.finished[e.NodeID] = true
		}
	case GraphEdgeTaken:
		f.activate(e.Edge, Taken)
	case GraphEdgeSkipped:
		f.activate(e.Edge, Skipped)
		for _, id := range f.gates.rejected {
			for _, path := range f.gates.plan.nodes[id].selectors {
				s.release(f, path)
			}
		}
	case NodeRunReasoningChunk:
		// Reasoning belongs to the live panel of an already reached response.
		// Never buffer it as text or replay it into later branches.
		path := e.Chunk.Selector
		if s.output == nil || len(path) != 2 || path[0] != e.NodeID || path[1] != "reasoning_content" || f.gates.skipped(e.NodeID) {
			return nil
		}
		if _, ok := f.gates.plan.nodes[e.NodeID]; !ok {
			return nil
		}
		for _, q := range f.sessions {
			for _, segment := range f.gates.plan.nodes[q.id].template {
				ref := segment.Selector
				if len(ref) >= 2 && ref[0] == e.NodeID && (ref[1] == "text" || ref[1] == "reasoning_content") {
					return s.deliver(ctx, q.slot, e)
				}
			}
		}
		return nil
	case NodeRunStreamChunk:
		if len(e.Chunk.Selector) < 2 || e.Chunk.Selector[0] != e.NodeID || f.gates.skipped(e.NodeID) {
			return nil
		}
		if _, known := f.gates.plan.nodes[e.NodeID]; !known {
			return nil
		}
		src := f.refs[streamKey(e.Chunk.Selector)]
		if src == nil || src.closed {
			return nil
		}
		part := textPart{id: e.InvocationID, attempt: e.Attempt, text: e.Chunk.Text, final: e.Chunk.Final}
		if part.size() > s.MaxBufferBytes-s.buffered {
			return ErrResponseBuffer
		}
		s.buffered += part.size()
		src.pending = append(src.pending, part)
		src.started, src.closed = true, part.final
	case FrameFinished:
		f.order.closed = true
		f.order.failed = e.Status != Succeeded
		if f.order.failed {
			s.discard(f.order)
		} else {
			if err := s.flush(ctx, f); err != nil {
				return err
			}
			for _, q := range f.sessions {
				q.slot.closed = true
			}
		}
		delete(s.frames, e.FrameID)
		for _, src := range f.refs {
			s.buffered -= src.history.Len()
			for _, part := range src.pending {
				s.buffered -= part.size()
			}
		}
		return s.drain(ctx, &s.order)
	default:
		return nil
	}
	if err := s.flush(ctx, f); err != nil {
		return err
	}
	return s.drain(ctx, &s.order)
}

func (s *ResponseStream) flush(ctx context.Context, f *responseFrame) error {
	for len(f.sessions) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := &f.sessions[0]
		n := f.gates.plan.nodes[q.id]
		if q.index == len(n.template) {
			if f.id != "root" && n.Type == "answer" {
				if err := s.emit(ctx, f, n, Selector{n.ID, "answer"}, textPart{final: true}); err != nil {
					return err
				}
			}
			q.slot.closed = true
			f.sessions[0] = reply{}
			f.sessions = f.sessions[1:]
			continue
		}
		seg := n.template[q.index]
		last := q.index == len(n.template)-1
		if seg.Selector == nil {
			if err := s.emit(ctx, f, n, Selector{n.ID, "answer"}, textPart{text: seg.Text, final: last}); err != nil {
				return err
			}
		} else if !f.gates.skipped(seg.Selector[0]) {
			complete, err := s.read(ctx, f, n, seg.Selector, last)
			if err != nil {
				return err
			}
			if !complete {
				return nil
			}
		}
		if seg.Selector != nil {
			s.release(f, seg.Selector)
		}
		q.index++
	}
	return nil
}

// Discard buffered text as soon as the last possible use has been
// consumed or rejected, even when its producer is still running.
func (s *ResponseStream) release(f *responseFrame, path Selector) {
	key := streamKey(path)
	src := f.refs[key]
	if src == nil {
		return
	}
	src.remaining--
	if src.remaining > 0 {
		return
	}
	s.buffered -= src.history.Len()
	for _, part := range src.pending {
		s.buffered -= part.size()
	}
	delete(f.refs, key)
}

func (s *ResponseStream) read(ctx context.Context, f *responseFrame, reply Node, path Selector, last bool) (bool, error) {
	n, ok := f.gates.plan.nodes[path[0]]
	if !ok {
		n = reply
	}
	src := f.refs[streamKey(path)]
	if src == nil || !src.started {
		v, present := f.values.Get(path)
		if !present {
			if f.id != "root" && (f.finished[n.ID] || f.order.closed) {
				return true, nil
			}
			return false, nil
		}
		return true, s.emit(ctx, f, n, path, textPart{text: v.Markdown(), final: last})
	}
	if len(src.pending) == 0 && src.closed {
		return true, s.emit(ctx, f, reply, Selector{reply.ID, "answer"}, textPart{text: src.history.String(), final: last})
	}
	for len(src.pending) > 0 {
		part := src.pending[0]
		src.pending[0] = textPart{}
		src.pending = src.pending[1:]
		s.buffered -= part.size()
		if src.remaining > 1 {
			src.history.WriteString(part.text)
			s.buffered += len(part.text)
		}
		if err := s.emit(ctx, f, n, path, part); err != nil {
			return false, err
		}
	}
	src.pending = nil
	return src.closed, nil
}

func (s *ResponseStream) emit(ctx context.Context, f *responseFrame, n Node, path Selector, part textPart) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.output == nil {
		return nil
	}
	q := f.sessions[0]
	if f.id != "root" {
		response := f.gates.plan.nodes[q.id]
		if response.Type == "answer" && q.index < len(response.template) {
			if part.text == "" {
				return nil
			}
			n = response
			path = Selector{response.ID, "answer"}
			part.id, part.final = "", false
		}
	}
	if part.id == "" {
		if f.executions[n.ID] == "" {
			f.executions[n.ID] = uuid.NewString()
		}
		part.id = f.executions[n.ID]
	}
	return s.deliver(ctx, q.slot, Event{Kind: NodeRunStreamChunk, RunID: s.runID, FrameID: f.id,
		NodeID: n.ID, NodeVersion: "1", ExecutorVersion: n.Version, NodeType: n.Type, Attempt: max(1, part.attempt), InvocationID: part.id,
		Chunk: Chunk{Selector: slices.Clone(path), Text: part.text, Final: part.final}})
}
