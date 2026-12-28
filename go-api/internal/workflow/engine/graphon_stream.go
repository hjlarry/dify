package engine

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type pythonSession struct {
	Node      string `json:"node_id"`
	Index     int
	Positions map[int]int `json:"segment_positions"`
	Streams   map[int]int `json:"segment_streams"`
}
type pythonChunk struct {
	ID       string
	Frame    string `json:"frame_id"`
	Node     string `json:"node_id"`
	Selector Selector
	Text     string `json:"chunk"`
	Final    bool   `json:"is_final"`
	Retry    int    `json:"retry_index"`
}
type pythonSource struct {
	Selector Selector
	Events   []pythonChunk
	Closed   bool
}

type pythonFilterFrame struct {
	Start *struct {
		ID   string `json:"frame_id"`
		Root string `json:"root_node_id"`
	}
	Nodes      []string          `json:"response_nodes"`
	Active     *pythonSession    `json:"active_session"`
	Waiting    []pythonSession   `json:"waiting_sessions"`
	Pending    []pythonSession   `json:"pending_sessions"`
	Executions map[string]string `json:"node_execution_ids"`
	Finished   []string          `json:"finished_nodes"`
	Taken      []string          `json:"taken_edges"`
	Rejected   []string          `json:"rejected_edges"`
	Buffers    []pythonSource    `json:"stream_buffers"`
	Positions  []struct {
		Selector Selector
		Position int
	} `json:"stream_positions"`
	Closed  []Selector `json:"closed_streams"`
	Sources []pythonSource
	Latest  []struct {
		Selector Selector
		Source   int
	} `json:"latest_sources"`
	Replies map[string]int
}

type pythonOrder struct {
	Frame            string `json:"frame_id"`
	Entries          []json.RawMessage
	Finished, Failed bool
	Waiting          bool `json:"waiting_after_failure"`
}

type pythonContainerOrder struct {
	Key              []string `json:"container_key"`
	Invocation       string   `json:"invocation_id"`
	Frames           map[int]pythonOrder
	Next             int `json:"next_index"`
	Finished, Failed bool
	Waiting          bool `json:"waiting_after_failure"`
}

type pythonFilter struct {
	saved         map[string]savedFrame
	plans         map[string]*Plan
	Type, Version string
	Started       bool
	Frames        map[string]pythonFilterFrame
	Order         pythonOrder
	Replies       []struct {
		Events              []pythonChunk
		Finished, Displayed bool
	}
}

func pythonStream(data []byte, c *checkpoint, plans map[string]*Plan) (*savedStream, error) {
	var filter pythonFilter
	legacy := len(data) == 0
	if legacy {
		filter.Frames = map[string]pythonFilterFrame{"root": {}}
		filter.Order.Frame = "root"
	} else {
		if json.Unmarshal(data, &filter) != nil || filter.Type != "ResponseStreamFilter" {
			return nil, ErrCheckpoint
		}
		switch filter.Version {
		case "4.0":
			if !filter.Started || filter.Order.Frame != "root" || filter.Order.Finished || filter.Frames == nil {
				return nil, ErrCheckpoint
			}
		case "3.0", "2.0", "1.0":
			var historical pythonFilterFrame
			if json.Unmarshal(data, &historical) != nil {
				return nil, ErrCheckpoint
			}
			filter.Frames = map[string]pythonFilterFrame{"root": historical}
			filter.Order.Frame = "root"
		default:
			return nil, ErrCheckpoint
		}
	}
	filter.saved = map[string]savedFrame{}
	filter.plans = plans
	for _, f := range c.Frames {
		filter.saved[f.ID] = f
	}
	root, ok := filter.Frames["root"]
	if !ok {
		return nil, ErrCheckpoint
	}
	o, err := filter.frame(plans["root"], c.Frames[0], root, filter.Order, legacy)
	if err != nil {
		return nil, err
	}
	return &savedStream{Order: o}, nil
}

func (filter pythonFilter) frame(p *Plan, sf savedFrame, py pythonFilterFrame, order pythonOrder, legacy bool) (savedOrder, error) {
	if py.Start != nil && (py.Start.ID != sf.ID || py.Start.Root != p.root) {
		return savedOrder{}, ErrCheckpoint
	}
	sched, err := restoreSchedule(p, sf)
	if err != nil {
		return savedOrder{}, err
	}
	pool, err := RestorePool(sf.Variables)
	if err != nil {
		return savedOrder{}, ErrCheckpoint
	}
	f, reachable, err := restoreReplyFrame(&frame{id: sf.ID, schedule: sched, pool: pool}, &replyOrder{})
	if err != nil {
		return savedOrder{}, err
	}
	for _, id := range py.Taken {
		if sched.edges[id] != Taken {
			return savedOrder{}, ErrCheckpoint
		}
	}
	for _, id := range py.Rejected {
		if sched.edges[id] != Skipped {
			return savedOrder{}, ErrCheckpoint
		}
	}
	o := savedOrder{Frame: sf.ID, Executions: py.Executions, Sources: map[string]savedSource{}, Waiting: order.Waiting}
	// A missing historical filter has no byte cursor. Completed response nodes
	// have already been published. Replay only unfinished reachable templates.
	var active []pythonSession
	if legacy {
		for _, id := range p.responses {
			if reachable[id] && !f.finished[id] {
				active = append(active, pythonSession{Node: id})
			}
		}
	} else {
		if py.Active != nil {
			active = append(active, *py.Active)
		}
		active = append(active, py.Waiting...)
	}
	sessions := map[string]pythonSession{}
	for _, q := range active {
		if q.Index < 0 || !reachable[q.Node] || q.Index > len(p.nodes[q.Node].template) || sessions[q.Node].Node != "" {
			return savedOrder{}, ErrCheckpoint
		}
		sessions[q.Node] = q
	}
	for _, q := range py.Pending {
		if !slices.Contains(p.responses, q.Node) || q.Index < 0 || q.Index > len(p.nodes[q.Node].template) {
			return savedOrder{}, ErrCheckpoint
		}
	}
	for _, id := range p.responses {
		q, live := sessions[id]
		if f.gates.skipped(id) || reachable[id] && !live {
			continue
		}
		for _, seg := range p.nodes[id].template[q.Index:] {
			if len(seg.Selector) < 2 {
				continue
			}
			k := streamKey(seg.Selector)
			ref := o.Sources[k]
			ref.Remaining++
			o.Sources[k] = ref
		}
	}
	if err := py.restoreBuffers(&o, active, p); err != nil {
		return savedOrder{}, err
	}
	if len(order.Entries) == 0 {
		for _, q := range active {
			o.Entries = append(o.Entries, savedEntry{Reply: q.Node, Index: q.Index})
		}
		return o, nil
	}
	for _, raw := range order.Entries {
		if len(raw) > 0 && raw[0] == '{' {
			slot, err := filter.container(raw, sf.ID)
			if err != nil {
				return savedOrder{}, err
			}
			o.Entries = append(o.Entries, slot)
			continue
		}
		var index int
		if json.Unmarshal(raw, &index) != nil || index < 0 || index >= len(filter.Replies) {
			return savedOrder{}, ErrCheckpoint
		}
		reply := filter.Replies[index]
		slot := savedEntry{Closed: reply.Finished}
		for name, k := range py.Replies {
			if k == index {
				if q, ok := sessions[name]; ok {
					slot.Reply, slot.Index = name, q.Index
					delete(sessions, name)
				}
			}
		}
		if slot.Reply == "" && !slot.Closed {
			return savedOrder{}, ErrCheckpoint
		}
		for _, ev := range reply.Events {
			n, ok := p.nodes[ev.Node]
			if !ok || ev.Frame != "" && ev.Frame != sf.ID {
				return savedOrder{}, ErrCheckpoint
			}
			slot.Chunks = append(slot.Chunks, savedChunk{Frame: sf.ID, Node: n.ID, Type: n.Type, Version: n.Version, Invocation: ev.ID, Attempt: ev.Retry + 1, Chunk: Chunk{Selector: ev.Selector, Text: ev.Text, Final: ev.Final}})
		}
		o.Entries = append(o.Entries, slot)
	}
	if len(sessions) > 0 {
		return savedOrder{}, ErrCheckpoint
	}
	return o, nil
}

func (py pythonFilterFrame) restoreBuffers(o *savedOrder, sessions []pythonSession, p *Plan) error {
	positions := map[string]int{}
	closed := map[string]bool{}
	for _, v := range py.Positions {
		positions[streamKey(v.Selector)] = v.Position
	}
	for _, path := range py.Closed {
		closed[streamKey(path)] = true
	}
	install := func(path Selector, src pythonSource, pos int) error {
		k := streamKey(path)
		if len(path) < 2 || pos < 0 || pos > len(src.Events) {
			return ErrCheckpoint
		}
		s, ok := o.Sources[k]
		if !ok {
			return nil
		}
		s.Closed = src.Closed || closed[k]
		s.Started = s.Closed || len(src.Events) > 0
		var history strings.Builder
		s.Pending = nil
		for i, ev := range src.Events {
			if !slices.Equal(ev.Selector, path) || ev.Node != path[0] || ev.Retry < 0 {
				return ErrCheckpoint
			}
			if i < pos {
				history.WriteString(ev.Text)
				continue
			}
			s.Pending = append(s.Pending, savedPart{ID: ev.ID, Text: ev.Text, Final: ev.Final, Attempt: ev.Retry + 1})
		}
		s.History = history.String()
		o.Sources[k] = s
		return nil
	}
	for _, src := range py.Buffers {
		if err := install(src.Selector, src, positions[streamKey(src.Selector)]); err != nil {
			return err
		}
	}
	for _, item := range py.Latest {
		if item.Source < 0 || item.Source >= len(py.Sources) {
			return ErrCheckpoint
		}
		if err := install(item.Selector, py.Sources[item.Source], 0); err != nil {
			return err
		}
	}
	for _, q := range sessions {
		template := p.nodes[q.Node].template
		if src, ok := q.Streams[q.Index]; ok {
			if src < 0 || src >= len(py.Sources) || q.Index >= len(template) {
				return ErrCheckpoint
			}
			if err := install(template[q.Index].Selector, py.Sources[src], q.Positions[q.Index]); err != nil {
				return err
			}
		}
	}
	return nil
}
func (filter pythonFilter) container(raw json.RawMessage, parent string) (savedEntry, error) {
	var data pythonContainerOrder
	if json.Unmarshal(raw, &data) != nil || len(data.Key) != 2 || data.Key[0] != parent || data.Invocation == "" || data.Next < 0 {
		return savedEntry{}, ErrCheckpoint
	}
	slot := savedEntry{Closed: data.Finished, Failed: data.Failed, Waiting: data.Waiting}
	if !slot.Closed {
		slot.Container = data.Invocation
	}
	for _, index := range slices.Sorted(maps.Keys(data.Frames)) {
		order := data.Frames[index]
		if index < data.Next {
			continue
		}
		frame, ok := filter.saved[order.Frame]
		if !ok {
			if !order.Finished {
				return savedEntry{}, ErrCheckpoint
			}
			closed := savedOrder{Closed: true, Failed: order.Failed}
			for _, item := range order.Entries {
				var n int
				if json.Unmarshal(item, &n) != nil || n < 0 || n >= len(filter.Replies) || !filter.Replies[n].Finished {
					return savedEntry{}, ErrCheckpoint
				}
				entry := savedEntry{Closed: true}
				for _, chunk := range filter.Replies[n].Events {
					if chunk.Frame != order.Frame {
						return savedEntry{}, ErrCheckpoint
					}
					entry.Chunks = append(entry.Chunks, savedChunk{Frame: order.Frame, Node: chunk.Node, Type: "answer", Version: "1", Invocation: chunk.ID, Attempt: chunk.Retry + 1, Chunk: Chunk{Selector: chunk.Selector, Text: chunk.Text, Final: chunk.Final}})
				}
				closed.Entries = append(closed.Entries, entry)
			}
			slot.Children = append(slot.Children, closed)
			continue
		}
		py, present := filter.Frames[frame.ID]
		if !present || order.Finished || frame.Parent != parent || frame.Caller != data.Invocation || frame.Index != index {
			return savedEntry{}, ErrCheckpoint
		}
		o, err := filter.frame(filter.plans[frame.ID], frame, py, order, false)
		if err != nil {
			return savedEntry{}, err
		}
		slot.Children = append(slot.Children, o)
	}
	return slot, nil
}
