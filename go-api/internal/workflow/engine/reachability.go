package engine

import "slices"

// A reply becomes eligible as soon as one path can reach it. Ordinary
// edges do not wait for node completion. Branch decisions, responses,
// containers and writers of referenced values do.
type candidate struct {
	id   string
	seen map[string]bool
}

type reachability struct {
	plan      *Plan
	decisions map[string]EdgeState
	waiting   []candidate
	rejected  []string
	// Count remaining paths into each node by live incoming edges. An edge
	// can be cut by a skipped ancestor before its own event arrives.
	incoming map[string]int
}

func newReachability(p *Plan) *reachability {
	r := &reachability{plan: p, decisions: map[string]EdgeState{}, incoming: map[string]int{p.root: 1}}
	pending := []string{p.root}
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		for _, e := range p.outgoing[id] {
			if r.incoming[e.Target] == 0 {
				pending = append(pending, e.Target)
			}
			r.incoming[e.Target]++
		}
	}
	ids := p.Responses()
	slices.Sort(ids)
	for _, id := range ids {
		if r.incoming[id] > 0 {
			r.waiting = append(r.waiting, candidate{id: id, seen: map[string]bool{}})
		}
	}
	return r
}

func (r *reachability) extend(c candidate, start string) {
	pending := []string{start}
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if c.seen[id] || r.incoming[id] == 0 {
			continue
		}
		c.seen[id] = true
		if id == c.id {
			return
		}
		blocks := r.plan.BlocksResponse(id, c.id)
		for _, e := range r.plan.outgoing[id] {
			decision := r.decisions[e.ID]
			if decision == Skipped || blocks && decision != Taken {
				continue
			}
			pending = append(pending, e.Target)
		}
	}
}

func (r *reachability) cut(edge Edge) {
	if r.incoming[edge.Source] == 0 {
		return
	}
	pending := []string{edge.Target}
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if r.incoming[id] == 0 {
			continue
		}
		r.incoming[id]--
		if r.incoming[id] != 0 {
			continue
		}
		for _, e := range r.plan.outgoing[id] {
			if r.decisions[e.ID] != Skipped {
				pending = append(pending, e.Target)
			}
		}
	}
}

// Observe only decisions already delivered to the filter. A buffered
// consumer must never read the dispatcher's future state.
func (r *reachability) advance(edge Edge, state EdgeState) []string {
	r.rejected = r.rejected[:0]
	if state != Unknown {
		if _, seen := r.decisions[edge.ID]; seen {
			return nil
		}
		r.decisions[edge.ID] = state
		if state == Skipped {
			r.cut(edge)
		}
	}
	var ready []string
	pending := r.waiting[:0]
	for _, c := range r.waiting {
		if r.incoming[c.id] == 0 {
			r.rejected = append(r.rejected, c.id)
			continue
		}
		if state == Unknown {
			r.extend(c, r.plan.root)
		} else if state == Taken && c.seen[edge.Source] {
			r.extend(c, edge.Target)
		}
		if c.seen[c.id] {
			ready = append(ready, c.id)
		} else {
			pending = append(pending, c)
		}
	}
	clear(r.waiting[len(pending):])
	r.waiting = pending
	return ready
}

func (r *reachability) skipped(node string) bool {
	_, exists := r.plan.nodes[node]
	return exists && r.incoming[node] == 0
}
