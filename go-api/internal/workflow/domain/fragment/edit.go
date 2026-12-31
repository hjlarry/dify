package fragment

import (
	"cmp"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const invalidSettings = "Invalid node settings. Inspect the node schema and correct the group."

func (s *editState) edit(op Operation) error {
	key, target := s.resolve(op.ID), s.resolve(op.Target)
	switch op.Kind {
	case "bind_alias":
		if _, ok := s.aliases[op.ID]; ok || s.nodes[op.ID] != nil || global(op.ID) || s.deleted[op.ID] || s.nodes[target] == nil {
			return errtext.New("Alias must be fresh and target an existing node.")
		}
		s.aliases[op.ID] = target
		return nil
	case "link", "unlink":
		return s.connect(op, key, target)
	case "add_variable":
		id, err := s.addVariable(op)
		if id != "" {
			s.edited[id] = true
		}
		return err
	case "delete":
		if s.deleted[key] {
			return nil
		}
	}
	n, err := s.node(key)
	if err != nil {
		return err
	}
	switch op.Kind {
	case "delete":
		if n.Protected || entry(n.Kind()) || start(n.Kind()) {
			return errtext.New("Cannot delete a protected entry independently. Keep it when editing its container.")
		}
		for id, node := range s.nodes {
			if id == key || node.Parent == key {
				s.deleted[id] = true
				delete(s.nodes, id)
			}
		}
		s.order = slices.DeleteFunc(s.order, func(id string) bool { return s.deleted[id] })
		s.links = slices.DeleteFunc(s.links, func(l Link) bool { return s.deleted[l.Source] || s.deleted[l.Target] })
	case "move":
		if target != "" {
			if _, err := s.node(target); err != nil {
				return err
			}
		}
		s.place(key, op)
	case "move_to_container":
		parent, err := s.node(op.Parent)
		if err != nil {
			return err
		}
		return s.move(n, parent)
	case "input":
		return addStartFields(n, op.Fields)
	case "update":
		if n.Kind() != native(op.NodeType) {
			return errtext.New("Update target type mismatch.")
		}
		if err := checkKeys(op.Config); err != nil {
			return err
		}
		merge(n.Data, op.Config)
		n.order = n.order.patch(op.order)
		if op.Title != "" {
			n.Data["title"] = op.Title
		}
		s.edited[key] = true
	case "replace_variable_reference":
		return s.replace(n, pathParts(op.Config["old"]), pathParts(op.Config["new"]))
	default:
		return errtext.New("Unsupported edit.")
	}
	return nil
}

func addStartFields(n *Node, fields []Field) error {
	if !start(n.Kind()) {
		return errtext.New("Input requires the existing Start.")
	}
	n.Data["type"] = "start"
	for _, field := range fields {
		typ := map[string]string{"string": "paragraph", "integer": "number", "number": "number", "boolean": "checkbox", "object": "json_object"}[field.Type]
		if _, exists := outputs(*n).types[field.Name]; typ == "" || exists {
			return errtext.New("Start inputs must be new string, number, integer, boolean or object fields.")
		}
		v := Object{"variable": field.Name, "label": field.Name, "type": typ, "required": true, "options": []any{}}
		if typ == "paragraph" {
			v["max_length"] = 4096
		}
		vars := list(n.Data["variables"])
		if _, ok := n.Data["variables"]; ok && vars == nil {
			return errtext.New(invalidSettings)
		}
		n.Data["variables"] = append(vars, v)
	}
	return nil
}

func (s *editState) connect(op Operation, key, target string) error {
	handle := cmp.Or(op.Handle, "source")
	if source := s.nodes[key]; handle == "start" && source != nil && container(source.Kind()) {
		key, handle = text(source.Data["start_node_id"]), "source"
	}
	if !validID(key) || !validID(target) {
		return errtext.New(invalidSettings)
	}
	edge := Link{key, target, handle}
	index := slices.Index(s.links, edge)
	if op.Kind == "unlink" {
		if index >= 0 {
			s.links = slices.Delete(s.links, index, index+1)
		} else if !s.deleted[key] && !s.deleted[target] {
			return errtext.New("Cannot unlink a missing connection.")
		}
		return nil
	}
	src, dest := s.nodes[key], s.nodes[target]
	if src != nil && dest != nil {
		if src.Parent != "" && dest.Parent == "" && (entry(src.Kind()) && s.created[target] || s.resolve(op.Parent) == src.Parent) {
			p, err := s.node(src.Parent)
			if err != nil {
				return err
			}
			if err := s.move(dest, p); err != nil {
				return err
			}
		}
		if via := text(op.Config["collect_via"]); via != "" {
			collector, err := s.node(via)
			if err != nil {
				return err
			}
			if err := s.collect(dest, collector); err != nil {
				return err
			}
		}
	}
	if index < 0 {
		s.links = append(s.links, edge)
	}
	return nil
}

func (s *editState) move(n, parent *Node) error {
	kind := n.Kind()
	if !container(parent.Kind()) || n.Parent != "" || n.Protected || container(kind) || entry(kind) || start(kind) || kind == "end" || kind == "answer" || kind == "loop-end" || trigger(kind) || slices.ContainsFunc(s.links, func(e Link) bool { return e.Source == n.ID || e.Target == n.ID }) {
		return errtext.New("Only an isolated root step can move into a container. Unlink first.")
	}
	n.Parent = parent.ID
	return nil
}

func (s *editState) collect(n, collector *Node) error {
	parent, err := s.node(n.Parent)
	if err != nil {
		return err
	}
	read := []string{n.ID, "text"}
	var matches [][]string
	for _, raw := range list(collector.Data["items"]) {
		item := obj(raw)
		if item["operation"] == "append" && item["input_type"] == "variable" && slices.Equal(pathParts(item["value"]), read) {
			matches = append(matches, pathParts(item["variable_selector"]))
		}
	}
	if n.Kind() != "tool" || parent.Kind() != "loop" || collector.Kind() != "assigner" || collector.Parent != parent.ID || len(matches) != 1 {
		return errtext.New("Expected a matching loop append assignment.")
	}
	dest := matches[0]
	if len(dest) < 2 || dest[0] != parent.ID || outputs(*parent).types[dest[1]] != "array[string]" {
		return errtext.New("Expected a loop array of strings.")
	}
	for _, id := range s.order {
		consumer := s.nodes[id]
		if consumer.Kind() == "llm" && consumer.Parent == "" && slices.ContainsFunc(consumer.references(), func(p []string) bool { return slices.Equal(p, read) }) {
			if err := s.replace(consumer, read, dest); err != nil {
				return err
			}
		}
	}
	return nil
}
