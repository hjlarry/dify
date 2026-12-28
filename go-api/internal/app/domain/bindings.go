package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

type AgentReference struct{ Kind, Agent, Snapshot string }

// The browser can select a roster Agent but cannot choose its release.
// Immutable inline configurations must be scoped to this workflow and node.
func (g Graph) AgentReference(id string) (AgentReference, error) {
	data := g.nodes[id]
	delete(data, "agent_session_generation")
	raw := data["agent_binding"]
	if raw == nil {
		return AgentReference{}, nil
	}
	b := obj(raw)
	delete(b, "is_unavailable")
	ref := AgentReference{Kind: text(b["binding_type"]), Agent: text(b["agent_id"])}
	switch ref.Kind {
	case "inline_agent":
		ref.Snapshot = text(b["current_snapshot_id"])
		if ref.Agent == "" || ref.Snapshot == "" {
			return AgentReference{}, nil
		}
		if uuid.Validate(ref.Snapshot) != nil {
			return AgentReference{}, Invalid("Invalid inline Agent snapshot.")
		}
	case "roster_agent":
		delete(b, "current_snapshot_id")
	default:
		return AgentReference{}, Invalid("Invalid Agent binding.")
	}
	if uuid.Validate(ref.Agent) != nil {
		return AgentReference{}, Invalid("Invalid Agent id.")
	}
	return ref, nil
}

var referencePattern = regexp.MustCompile(`\{\{#([^{}#]+\.[^{}#]+)#\}\}`)

func promptRefs(prompt string) []View {
	seen := map[string]bool{}
	refs := []View{}
	for _, m := range referencePattern.FindAllStringSubmatch(prompt, -1) {
		parts := []string{}
		for _, s := range strings.Split(m[1], ".") {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) < 2 {
			continue
		}
		switch parts[0] {
		case "sys", "env", "conversation", "rag", "current", "last_run", "error_message", "$output":
			continue
		}
		key := strings.Join(parts, ".")
		if seen[key] {
			continue
		}
		seen[key] = true
		refs = append(refs, View{"selector": parts, "node_id": parts[0], "output": parts[1]})
	}
	return refs
}

func (g Graph) validateRefs(id string, refs []View) error {
	if len(refs) == 0 {
		return nil
	}
	parents := map[string][]string{}
	for _, edge := range g.edges {
		e := obj(edge)
		source, target := text(e["source"]), text(e["target"])
		parents[target] = append(parents[target], source)
	}
	visited := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, p := range parents[n] {
			if !visited[p] {
				queue = append(queue, p)
				visited[p] = true
			}
		}
	}
	for _, ref := range refs {
		source := text(ref["node_id"])
		if source == id || g.nodes[source] == nil || !visited[source] {
			return Invalid(fmt.Sprintf("Workflow Agent node %s references a missing or non-upstream node.", id))
		}
	}
	return nil
}

func (g Graph) AgentJob(id, previous string, ref AgentReference) (string, error) {
	data := g.nodes[id]
	job := map[string]any{"schema_version": 1, "mode": "tell_agent_what_to_do", "workflow_prompt": "", "continue_agent_session": true, "session_generation": "",
		"previous_node_output_refs": []any{}, "declared_outputs": []any{}, "human_contacts": []any{}, "metadata": map[string]any{"file_refs": nil, "agent_soul": nil}}
	if previous != "" {
		d := json.NewDecoder(strings.NewReader(previous))
		d.UseNumber()
		if d.Decode(&job) != nil || job == nil {
			return "", Invalid("Invalid saved Agent job.")
		}
	}
	enabled, ok := job["continue_agent_session"].(bool)
	if !ok {
		return "", Invalid("Invalid saved Agent session policy.")
	}
	generation := text(job["session_generation"])
	if v, sent := data["continue_agent_session"]; sent {
		mode, ok := v.(bool)
		if !ok {
			return "", Invalid("continue_agent_session must be a boolean.")
		}
		if mode != enabled {
			generation = uuid.NewString()
		}
		enabled = mode
	}
	if previous == "" {
		generation = uuid.NewString()
	}
	job["session_generation"], job["continue_agent_session"] = generation, enabled
	if v, ok := data["agent_task"].(string); ok {
		job["workflow_prompt"] = v
		job["previous_node_output_refs"] = promptRefs(v)
	}
	if v := data["agent_declared_outputs"]; v != nil {
		if _, ok := v.([]any); !ok {
			return "", Invalid("Agent declared outputs must be a list.")
		}
		job["declared_outputs"] = v
	}
	routes := obj(data["agent_output_routes"])
	if routes == nil {
		if data["agent_output_routes"] != nil {
			return "", Invalid("Invalid Agent output routes.")
		}
		routes = map[string]any{"enabled": false, "routes": []any{}}
	}
	out, ok := routes["routes"].([]any)
	if !ok && routes["routes"] != nil || routes["enabled"] == true && len(out) < 2 {
		return "", Invalid("Invalid Agent output routes.")
	}
	if v, exists := routes["enabled"]; exists {
		if _, ok := v.(bool); !ok {
			return "", Invalid("Invalid Agent output routes.")
		}
	}
	seen := map[string]bool{"source": true, "target": true, "fail-branch": true}
	refs := promptRefs(text(job["workflow_prompt"]))
	for _, v := range out {
		k := text(obj(v)["id"])
		if strings.TrimSpace(k) == "" || seen[k] {
			return "", Invalid("Invalid Agent route id.")
		}
		seen[k] = true
		if routes["enabled"] == true {
			refs = append(refs, promptRefs(text(obj(v)["name"]))...)
		}
	}
	if err := g.validateRefs(id, refs); err != nil {
		return "", err
	}
	job["output_routes"] = routes
	data["continue_agent_session"], data["agent_session_generation"] = enabled, generation
	if ref.Kind == "inline_agent" {
		if b := obj(data["agent_binding"]); b != nil {
			b["agent_id"], b["current_snapshot_id"] = ref.Agent, ref.Snapshot
		}
	}
	raw, err := json.Marshal(job)
	return string(raw), err
}

func (g Graph) GraphJSON() (string, error) {
	b, err := json.Marshal(g.body)
	return string(b), err
}

func (g Graph) ValidateAgentRoutes(id string) error {
	data := g.nodes[id]
	if obj(data["agent_output_routes"])["enabled"] == true && data["error_strategy"] == "default-value" {
		return Invalid("Output routes do not support the node-level default-value error strategy.")
	}
	return nil
}
