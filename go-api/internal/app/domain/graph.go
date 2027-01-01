package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type Graph struct {
	body             map[string]any
	nodes            map[string]map[string]any
	order, roots     []string
	edges            []any
	Triggers         int
	Native, External []string
}

func onlyKeys(m map[string]any, allowed ...string) bool {
	for k := range m {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}

func text(v any) string        { s, _ := v.(string); return s }
func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }

// InspectGraph follows the editor's lightweight save contract. Partial graphs,
// unknown node types and disconnected edges may be saved. Execution compiles
// the selected graph using the full Graphon validator.
func InspectGraph(raw []byte, force bool) (Graph, error) {
	g := Graph{nodes: map[string]map[string]any{}}
	var graph map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&graph); err != nil || graph == nil || !json.Valid(raw) {
		return g, Invalid("Invalid workflow graph: graph must be an object.")
	}
	g.body = graph
	if _, ok := graph["nodes"]; !ok {
		return g, nil
	}
	nodes, ok := graph["nodes"].([]any)
	if !ok {
		return g, Invalid("Invalid workflow graph: nodes must be a list.")
	}
	edges, hasEdges := graph["edges"].([]any)
	g.edges = edges
	if !force && len(nodes) == 0 && hasEdges && len(edges) == 0 {
		return g, Invalid("Saving an empty workflow requires force=true.")
	}
	start := false
	for i, v := range nodes {
		node := obj(v)
		location := fmt.Sprintf("Invalid workflow graph: nodes[%d]", i)
		if node == nil {
			return g, Invalid(location + " must be an object.")
		}
		data := obj(node["data"])
		if _, present := node["data"]; present && data == nil {
			return g, Invalid(location + ".data must be an object.")
		}
		if node["type"] == "custom-note" {
			continue
		}
		typ, ok := data["type"].(string)
		if !ok && data["type"] != nil {
			return g, Invalid(location + ".data.type must be text.")
		}
		id := text(node["id"])
		switch typ {
		case "start":
			start = true
			g.roots = append(g.roots, id)
		case "trigger-plugin", "trigger-schedule", "trigger-webhook":
			g.Triggers++
			g.roots = append(g.roots, id)
		case "agent", "agent-v2":
			if data["agent_node_kind"] == "external_a2a" {
				if !ExternalNode(data) {
					return g, Invalid("External Agents require a version 2 Agent node.")
				}
				if _, dup := g.nodes[id]; id == "" || dup {
					return g, Invalid("Invalid Agent node identity.")
				}
				g.External = append(g.External, id)
			}
			if data["version"] == "2" && data["agent_node_kind"] == "dify_agent" {
				if _, dup := g.nodes[id]; id == "" || dup {
					return g, Invalid("Invalid Agent node identity.")
				}
				g.Native = append(g.Native, id)
			}
		case "human-input":
			if data["version"] == "2" {
				return g, Invalid("Unsupported human-input version.")
			}
		}
		g.order = append(g.order, id)
		g.nodes[id] = data
	}
	if start && g.Triggers > 0 {
		return g, Invalid("Start node and trigger nodes cannot coexist in the same workflow")
	}
	for _, id := range g.order {
		data := g.nodes[id]
		switch data["type"] {
		case "human-input":
			if err := validateForm(id, data); err != nil {
				return g, err
			}
		case "tool":
			if err := validateTool(id, data, false); err != nil {
				return g, err
			}
		}
	}
	return g, nil
}

var actionID = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,19}$`)

func validateForm(id string, data map[string]any) error {
	for _, field := range []string{"inputs", "user_actions"} {
		raw, ok := data[field]
		if !ok {
			continue
		}
		items, ok := raw.([]any)
		if !ok {
			return Invalid("Invalid Human Input " + field + " for node " + id)
		}
		seen := map[string]bool{}
		for _, v := range items {
			item := obj(v)
			key := text(item["output_variable_name"])
			if field == "user_actions" {
				key = text(item["id"])
				title, ok := item["title"].(string)
				if !actionID.MatchString(key) || !ok || utf8.RuneCountInString(title) > 100 {
					return Invalid("Invalid Human Input action for node " + id)
				}
			}
			if key == "" || seen[key] {
				return Invalid("Invalid or duplicate Human Input " + field + " for node " + id)
			}
			seen[key] = true
		}
	}
	return nil
}

func (g Graph) depth(limit int) error {
	if limit <= 0 {
		return nil
	}
	next := map[string][]string{}
	for _, item := range g.edges {
		edge := obj(item)
		a, b := text(edge["source"]), text(edge["target"])
		if a != "" && b != "" && g.nodes[a] != nil && g.nodes[b] != nil {
			next[a] = append(next[a], b)
		}
	}
	pending := append([]string(nil), g.roots...)
	incoming := map[string]int{}
	seen := map[string]bool{}
	for i := 0; i < len(pending); i++ {
		id := pending[i]
		if seen[id] || id == "" {
			continue
		}
		seen[id] = true
		for _, to := range next[id] {
			incoming[to]++
			pending = append(pending, to)
		}
	}
	queue := []string{}
	depths := map[string]int{}
	for id := range seen {
		if incoming[id] == 0 {
			queue = append(queue, id)
			depths[id] = 1
		}
	}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		if depths[id] > limit {
			return Invalid(fmt.Sprintf("Maximum limit of %d nodes per workflow branch", limit))
		}
		for _, to := range next[id] {
			incoming[to]--
			depths[to] = max(depths[to], depths[id]+1)
			if incoming[to] == 0 {
				queue = append(queue, to)
			}
		}
	}
	if len(queue) != len(seen) {
		return Invalid("Workflow branches cannot contain cycles")
	}
	return nil
}

// EndUserPublishError carries the graph context used by both API surfaces.
type EndUserPublishError struct {
	Node    string
	Trigger bool
}

func (e *EndUserPublishError) Error() string {
	context := "workflow tools"
	if e.Trigger {
		context = "trigger workflows"
	}
	return "Node " + e.Node + ": EndUser credentials are not supported in " + context + "."
}

func (e *EndUserPublishError) Unwrap() error {
	if e.Trigger {
		return Invalid(e.Error())
	}
	return identity.Reject(400, "bad_request", e.Error())
}

type TriggerLimit struct{ Count int }

func (e *TriggerLimit) Error() string {
	return "The workflow has more trigger nodes than the workspace plan allows."
}

func (g Graph) ValidatePublish(p PublishPolicy, environment Variables, tool bool) error {
	if err := g.depth(p.MaxDepth); err != nil {
		return err
	}
	llms := map[string]bool{}
	for _, v := range environment {
		if v.Type == "llm" {
			llms[v.Name] = true
		}
	}
	for _, id := range g.order {
		d := g.nodes[id]
		switch d["type"] {
		case "llm":
			if d["model_selector"] == nil {
				continue
			}
			s, _ := d["model_selector"].([]any)
			if len(s) > 0 && s[0] != "env" {
				continue
			}
			if len(s) != 2 || strings.TrimSpace(text(s[1])) == "" {
				return Invalid("Invalid LLM environment variable selector")
			}
			if !llms[text(s[1])] {
				return Invalid(fmt.Sprintf("LLM environment variable '%s' was not found or is not an LLM variable", s[1]))
			}
		case "tool":
			if err := validateTool(id, d, true); err != nil {
				return err
			}
			if d["credential_source"] == "end_user" {
				if g.Triggers != 0 {
					return &EndUserPublishError{Node: id, Trigger: true}
				}
				if tool {
					return &EndUserPublishError{Node: id}
				}
			}
			if d["credential_source"] == "reuse_node" {
				if err := g.checkReuse(id, d); err != nil {
					return err
				}
			}
		}
	}
	if p.Sandbox && g.Triggers > 2 {
		return &TriggerLimit{Count: g.Triggers}
	}
	return nil
}

func ValidateFeatures(raw []byte) error {
	var features map[string]any
	if err := json.Unmarshal(raw, &features); err != nil || features == nil {
		return Invalid("Workflow features must be an object.")
	}
	for k, v := range features {
		switch k {
		case "opening_statement":
			if _, ok := v.(string); !ok && v != nil {
				return Invalid("Invalid opening_statement.")
			}
		case "suggested_questions":
			if _, ok := v.([]any); !ok && v != nil {
				return Invalid("Invalid suggested_questions.")
			}
		case "suggested_questions_after_answer", "text_to_speech", "speech_to_text", "retriever_resource", "sensitive_word_avoidance", "file_upload":
			if v == nil {
				continue
			}
			if obj(v) == nil {
				return Invalid("Invalid feature: " + k)
			}
			if enabled, ok := obj(v)["enabled"]; ok {
				if _, ok := enabled.(bool); !ok {
					return Invalid("Invalid enabled flag: " + k)
				}
			}
		}
	}
	return nil
}

func (g Graph) NodeType(id string) (string, bool) {
	node, ok := g.nodes[id]
	return text(node["type"]), ok
}

func (g Graph) NodeTitle(id string) string { return text(g.nodes[id]["title"]) }
