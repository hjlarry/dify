package fragment

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type editState struct {
	draftGraph
	opts                               EditorOptions
	placements                         []Placement
	created, edited, deleted, failures map[string]bool
}

func beginEdits(d Draft, opts EditorOptions) (editState, error) {
	graph, err := newGraph(d, opts.Chat)
	if err != nil {
		return editState{}, err
	}
	return editState{draftGraph: graph, opts: opts, created: map[string]bool{}, edited: map[string]bool{}, deleted: map[string]bool{}, failures: map[string]bool{}}, nil
}

func (s editState) fork() editState {
	s.order = slices.Clone(s.order)
	s.nodes = maps.Clone(s.nodes)
	for id, old := range s.nodes {
		n := *old
		n.Data = obj(cloneValue(n.Data))
		s.nodes[id] = &n
	}
	s.aliases = maps.Clone(s.aliases)
	s.links = slices.Clone(s.links)
	s.placements = slices.Clone(s.placements)
	s.environment = slices.Clone(s.environment)
	s.conversation = slices.Clone(s.conversation)
	s.created = maps.Clone(s.created)
	s.edited = maps.Clone(s.edited)
	s.deleted = maps.Clone(s.deleted)
	s.failures = maps.Clone(s.failures)
	return s
}

func creation(kind string) bool {
	switch kind {
	case "llm", "tool", "node", "answer", "end", "fail", "code":
		return true
	}
	return false
}

func start(kind string) bool   { return kind == "start" || kind == "start-placeholder" }
func trigger(kind string) bool { return strings.HasPrefix(kind, "trigger-") }
func native(kind string) string {
	if kind == "agent-v2" {
		return "agent"
	}
	return kind
}

// Apply is atomic even when some nodes reference aliases created later
// in the group. The private candidate becomes visible only after the
// entire group has been normalized and passed the size checks.
func (s *editState) Apply(group []Operation) error {
	next := s.fork()
	deleting := map[string]bool{}
	for _, op := range group {
		if op.Kind == "delete" {
			deleting[s.resolve(op.ID)] = true
		}
		if creation(op.Kind) {
			if err := next.create(op); err != nil {
				return err
			}
		}
	}
	for _, op := range group {
		if creation(op.Kind) {
			continue
		}
		n := next.nodes[next.resolve(op.ID)]
		if op.Kind == "delete" && n != nil && deleting[n.Parent] && entry(n.Kind()) {
			continue
		}
		if err := next.edit(op); err != nil {
			return err
		}
	}
	next.normalize()
	if len(next.nodes) > 1000 || len(next.links) > 4000 {
		return errtext.New("Draft exceeds the editor size limit.")
	}
	*s = next
	return nil
}

func (s *editState) create(op Operation) error {
	raw := op.Kind
	switch raw {
	case "node":
		raw = op.NodeType
	case "fail":
		raw = "code"
	}
	kind := native(raw)
	if existing := s.nodes[op.ID]; existing != nil {
		return errtext.Errorf(`Duplicate or reserved node alias: %s already exists (type="%s"). Do not repeat accepted creations; use kind="update" with node_type="%s" to edit it in place, or choose a fresh alias for a new node.`, op.ID, existing.Kind(), existing.Kind())
	}
	if _, ok := s.aliases[op.ID]; ok || global(op.ID) || op.ID == "rag" || s.deleted[op.ID] {
		return errtext.Errorf(`Duplicate or reserved node alias: %s. Choose a fresh alias or use kind="update".`, op.ID)
	}
	if _, ok := nodeTypes[raw]; !ok || len(s.opts.Available) > 0 && !slices.Contains(s.opts.Available, raw) && !slices.Contains(s.opts.Available, kind) {
		return errtext.Errorf("Unavailable node type: %s", raw)
	}
	if s.chat && kind == "end" || !s.chat && kind == "answer" {
		return errtext.New("Incompatible output node for this editor.")
	}
	if kind == "start" {
		for _, n := range s.nodes {
			if start(n.Kind()) {
				return errtext.New("Reuse the existing entry with input.")
			}
		}
	}
	var parent string
	if op.Parent != "" {
		p, err := s.node(op.Parent)
		if err != nil {
			return err
		}
		if !container(p.Kind()) || container(kind) || kind == "start" || kind == "end" || trigger(kind) {
			return errtext.New("Invalid container or child type.")
		}
		parent = p.ID
	}
	if kind == "loop-end" && (parent == "" || s.nodes[parent].Kind() != "loop") {
		return errtext.New("Loop end requires a loop parent.")
	}
	id := uuid.NewString()
	s.aliases[op.ID] = id
	s.created[id] = true
	data := Object{}
	if op.Kind == "node" {
		data = s.opts.Catalog.defaults(kind)
	}
	data["type"] = kind
	data["title"] = cmp.Or(op.Title, op.Tool, strings.ToUpper(kind))
	data["desc"] = ""
	if raw != kind {
		data["version"] = "2"
	}
	if modelNode(kind) {
		data["model"] = s.opts.model()
	}
	if kind == "llm" {
		data["context"] = Object{"enabled": false, "variable_selector": []any{}}
	}
	if kind == "loop" {
		maps.Copy(data, Object{"loop_count": 10, "break_conditions": []any{}, "logical_operator": "and", "loop_variables": []any{}})
	}
	if container(kind) {
		alias := op.ID + ".start"
		entryID := id + "start"
		if _, ok := s.aliases[alias]; ok || s.nodes[alias] != nil {
			return errtext.New("Duplicate entry alias.")
		}
		data["start_node_id"] = entryID
		s.aliases[alias] = entryID
		s.nodes[entryID] = &Node{ID: entryID, Parent: id, Data: Object{"type": kind + "-start", "title": "", "desc": ""}, Outputs: []string{}, Handles: []string{}}
		s.created[entryID] = true
		s.order = append(s.order, entryID)
	}
	if op.Kind == "node" {
		if err := checkKeys(op.Config); err != nil {
			return err
		}
		merge(data, op.Config)
	} else {
		shorthand, err := s.opts.shorthand(op)
		if err != nil {
			return err
		}
		if op.Kind == "fail" {
			s.failures[id] = true
		}
		maps.Copy(data, shorthand)
	}
	s.nodes[id] = &Node{ID: id, Parent: parent, Data: data, Outputs: []string{}, Handles: []string{}, order: op.nodeOrder()}
	s.order = append(s.order, id)
	s.place(id, op)
	return nil
}

func (s *editState) place(id string, op Operation) {
	s.placements = append(s.placements, Placement{ID: id, Target: s.resolve(op.Target), DX: Coordinate(op.DX), DY: Coordinate(op.DY)})
}
