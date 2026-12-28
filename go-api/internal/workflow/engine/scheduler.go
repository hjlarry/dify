package engine

import "fmt"

type EdgeState string

const (
	Unknown EdgeState = "unknown"
	Taken   EdgeState = "taken"
	Skipped EdgeState = "skipped"
)

type stage uint8

const (
	waiting stage = iota
	queued
	running
	finished
	bypassed
)

type progress struct {
	stage   stage
	pending int
	taken   int
}

// schedule belongs to one frame and is touched only by the dispatcher.
// pending counts edges, not predecessors: parallel edges must all resolve.
type schedule struct {
	plan  *Plan
	nodes map[string]*progress
	edges map[string]EdgeState
	ready []string
}

func newSchedule(p *Plan) *schedule {
	s := &schedule{plan: p, nodes: map[string]*progress{p.root: {stage: queued}}, edges: make(map[string]EdgeState, len(p.edges)), ready: []string{p.root}}
	// A graph can contain several independent triggers feeding the same join.
	// Incoming edges from unreachable entries are outside this execution.
	visit := []string{p.root}
	for len(visit) > 0 {
		id := visit[0]
		visit = visit[1:]
		for _, e := range p.outgoing[id] {
			n := s.nodes[e.Target]
			if n == nil {
				n = &progress{}
				s.nodes[e.Target] = n
				visit = append(visit, e.Target)
			}
			s.edges[e.ID] = Unknown
			n.pending++
		}
	}
	return s
}

func (s *schedule) pop() string {
	id := s.ready[0]
	s.ready = s.ready[1:]
	s.nodes[id].stage = running
	return id
}

// decide returns true when the target was bypassed and all its outgoing
// edges must also be skipped. A duplicate decision never schedules a node.
func (s *schedule) decide(e Edge, state EdgeState) (bool, error) {
	target := s.nodes[e.Target]
	if s.edges[e.ID] != Unknown || target == nil || target.stage != waiting || target.pending <= 0 || (state != Taken && state != Skipped) {
		return false, fmt.Errorf("invalid edge transition %s to %s", e.ID, state)
	}
	s.edges[e.ID] = state
	target.pending--
	if state == Taken {
		target.taken++
	}
	if target.pending != 0 {
		return false, nil
	}
	if target.taken == 0 {
		target.stage = bypassed
		return true, nil
	}
	target.stage = queued
	s.ready = append(s.ready, e.Target)
	return false, nil
}

func (s *schedule) complete() bool {
	for _, state := range s.nodes {
		if state.stage != finished && state.stage != bypassed {
			return false
		}
	}
	return true
}

// advance resolves rejected paths in depth-first DSL order before taking
// selected edges. An explicit stack handles deep chains without recursion.
func (s *schedule) advance(node Node, handle string, emit func(EventKind, Edge) error) error {
	edges := s.plan.outgoing[node.ID]
	if node.Execution == Branch {
		var stack []Edge
		for i := len(edges) - 1; i >= 0; i-- {
			if edges[i].SourceHandle != handle {
				stack = append(stack, edges[i])
			}
		}
		for len(stack) > 0 {
			idx := len(stack) - 1
			e := stack[idx]
			stack = stack[:idx]
			skipped, err := s.decide(e, Skipped)
			if err != nil {
				return err
			}
			if err := emit(GraphEdgeSkipped, e); err != nil {
				return err
			}
			if skipped {
				next := s.plan.outgoing[e.Target]
				for i := len(next) - 1; i >= 0; i-- {
					stack = append(stack, next[i])
				}
			}
		}
	}
	for _, e := range edges {
		if node.Execution == Branch && e.SourceHandle != handle {
			continue
		}
		if _, err := s.decide(e, Taken); err != nil {
			return err
		}
		if err := emit(GraphEdgeTaken, e); err != nil {
			return err
		}
	}
	return nil
}
