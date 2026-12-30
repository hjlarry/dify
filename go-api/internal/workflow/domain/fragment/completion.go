package fragment

import (
	"fmt"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func shortMessage(s string, limit int) string { return fmt.Sprintf("%.*s", limit, s) }
func diagnosticJSON(v any) string             { return pyjson.Format([]byte(jsonText(v)), true) }

// A partial view cannot validate the full graph. Verify link identities
// and detect references surviving a deletion using only public summaries.
func (s *Snapshot) completionIssue(ops []Operation) string {
	known, removed := map[string]bool{}, map[string]bool{}
	for id, n := range s.byID {
		known[id] = true
		if container(n.Kind) {
			known[id+".start"] = true
		}
	}
	for _, op := range ops {
		if creation(op.Kind) {
			known[op.ID] = true
		}
		if op.Kind == "node" && container(op.NodeType) {
			known[op.ID+".start"] = true
		}
		if op.Kind == "delete" {
			removed[op.ID] = true
		}
	}
	for _, id := range s.order {
		n := s.byID[id]
		if removed[id] && entry(n.Kind) && !removed[n.Parent] {
			return shortMessage(fmt.Sprintf("%s is an automatic entry of %s. It cannot be deleted alone. Only if the author requested removal of the entire container, append its deletion. Otherwise clarify.", id, n.Parent), 1000)
		}
	}
	for _, id := range s.order {
		if removed[s.byID[id].Parent] {
			removed[id] = true
		}
	}
	for _, op := range ops {
		if op.Kind != "bind_alias" {
			continue
		}
		if _, ok := s.byID[op.Target]; !ok || known[op.ID] || removed[op.Target] {
			return "Alias binding conflicts with the canvas. Clarify the intended endpoint."
		}
		known[op.ID] = true
	}
	for _, op := range ops {
		if op.Kind != "link" {
			continue
		}
		for _, id := range []string{op.ID, op.Target} {
			if !known[id] || removed[id] {
				return shortMessage(fmt.Sprintf("Unknown node or alias: %.128s in link %s → %.128s. Do not repeat the link. Supply the missing creation if requested, or use bind_alias with id=unresolved alias and target=existing canvas ID. If unclear, ask for clarification.", id, op.ID, op.Target), 1000)
			}
		}
	}
	if len(removed) == 0 {
		return ""
	}
	type binding struct{ consumer, selector string }
	replacements := map[binding][]string{}
	updates := map[string]Object{}
	for _, op := range ops {
		switch op.Kind {
		case "replace_variable_reference":
			replacements[binding{op.ID, jsonText(op.Config["old"])}] = pathParts(op.Config["new"])
		case "update":
			if updates[op.ID] == nil {
				updates[op.ID] = Object{}
			}
			maps.Copy(updates[op.ID], op.Config)
		}
	}
	for _, id := range s.order {
		if removed[id] {
			continue
		}
		n := s.byID[id]
		for _, path := range n.References {
			current := path
			if next := replacements[binding{id, jsonText(path)}]; len(next) > 0 {
				current = next
			}
			if len(current) == 0 || len(path) == 0 || !removed[current[0]] {
				continue
			}
			if patch, ok := updates[id]; ok {
				if n.Kind != "answer" {
					continue
				}
				if answer, ok := patch["answer"].(string); ok && !strings.Contains(answer, formatToken(path)) {
					continue
				}
			}
			upstream := []any{}
			for _, edge := range s.canvas.Links {
				src, ok := s.byID[edge.Source]
				if edge.Target == path[0] && ok && !removed[edge.Source] {
					upstream = append(upstream, []any{edge.Source, nonNil(src.Outputs[:min(len(src.Outputs), 4)])})
					if len(upstream) == 3 {
						break
					}
				}
			}
			return shortMessage(fmt.Sprintf("Unresolved reference: %s (%s) reads deleted output %s. The deletion is already accepted. Append only missing bindings and links, then call final_result again, or clarify the intended output. Original upstream candidates: %s", id, n.Kind, diagnosticJSON(path), diagnosticJSON(upstream)), 1000)
		}
	}
	return ""
}
