package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func graphString(v any) string {
	switch v {
	case nil:
		return "None"
	case true:
		return "True"
	case false:
		return "False"
	}
	return fmt.Sprint(v)
}

func runnableNodes(graph map[string]any) map[string]any {
	nodes := map[string]any{}
	raw, _ := graph["nodes"].([]any)
	for _, item := range raw {
		node := obj(item)
		if node == nil {
			continue
		}
		data := editorData(obj(node["data"]))
		delete(data, "selected")
		delete(data, "_connectedSourceHandleIds")
		delete(data, "_connectedTargetHandleIds")
		nodes[graphString(node["id"])] = data
	}
	return nodes
}

func runnableEdges(graph map[string]any) map[string]bool {
	edges := map[string]bool{}
	raw, _ := graph["edges"].([]any)
	for _, item := range raw {
		edge := obj(item)
		if edge == nil {
			continue
		}
		handle, ok := edge["sourceHandle"]
		if !ok {
			handle = "source"
		}
		key := graphString(edge["source"]) + " → " + graphString(edge["target"]) + " (" + graphString(handle) + ")"
		edges[key] = true
	}
	return edges
}

func tokenVariables(vars Variables, group string) []any {
	out := make([]any, 0, len(vars))
	for _, v := range vars {
		typ := v.Type
		switch typ {
		case "number":
			if n, ok := v.Value.(json.Number); ok {
				typ = "integer"
				if strings.ContainsAny(n.String(), ".Ee") {
					typ = "float"
				}
			}
		case "llm":
			typ = "object"
		}
		selector := make([]any, len(v.Selector))
		for i, part := range v.Selector {
			selector[i] = part
		}
		if len(selector) == 0 || v.Type == "llm" {
			selector = []any{group, v.Name}
		}
		item := map[string]any{"id": v.ID, "name": v.Name, "description": v.Description, "value_type": typ, "selector": selector}
		if typ != "secret" {
			item["value"] = v.Value
		}
		out = append(out, item)
	}
	return out
}

// DraftHash guards a DSL replacement. Unlike the canvas GraphHash, layout
// and secret values are immaterial, while variable order and features count.
func (w WorkflowDocument) DraftHash() (string, error) {
	var edges []any
	for _, edge := range slices.Sorted(maps.Keys(runnableEdges(w.Graph))) {
		edges = append(edges, edge)
	}
	features := w.Features
	if features == nil {
		features = map[string]any{}
	}
	return contentHash(map[string]any{
		"graph":                  map[string]any{"nodes": runnableNodes(w.Graph), "edges": edges},
		"features":               features,
		"environment_variables":  tokenVariables(w.Environment, "env"),
		"conversation_variables": tokenVariables(w.Conversation, "conversation"),
	})
}

// RequireDraft checks an export precondition, including non-graph edits. An
// explicit empty token never matches an app without an initialized draft.
func (w *WorkflowDocument) RequireDraft(expected *string) error {
	if expected == nil {
		return nil
	}
	if w == nil {
		return ErrImportStale
	}
	token, err := w.DraftHash()
	if err != nil {
		return err
	}
	if token != *expected {
		return ErrImportStale
	}
	return nil
}
