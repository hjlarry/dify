package domain

import (
	"cmp"
	"encoding/json"

	"strings"
)

const composerCandidateLimit = 200

type CandidateVariable struct{ Name, Type string }
type ComposerCandidates struct {
	Node      string
	Graph     Graph
	Composer  AgentComposer
	Jobs      map[string]map[string]any
	Variables map[string][]CandidateVariable
}

// Preserve graph order in the result even for a diamond or a cyclic draft.
func (g Graph) UpstreamNodes(node string) []string {
	incoming := map[string][]string{}
	for _, edge := range g.edges {
		e := obj(edge)
		dst, src := text(e["target"]), text(e["source"])
		if dst != "" && src != "" {
			incoming[dst] = append(incoming[dst], src)
		}
	}
	seen := map[string]bool{node: true}
	queue := []string{node}
	for i := 0; i < len(queue); i++ {
		for _, source := range incoming[queue[i]] {
			if !seen[source] {
				seen[source] = true
				queue = append(queue, source)
			}
		}
	}
	var ids []string
	for _, id := range g.order {
		if id != node && seen[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

func StoredNodeJob(raw string) (map[string]any, error) {
	var job map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	schema := composerValidator().Properties["node_job"]
	if !json.Valid([]byte(raw)) || d.Decode(&job) != nil || job == nil || !normalizeNodeJob(job) || schema.Validate(job) != nil {
		return nil, ErrInvalid
	}
	composerDefaults(schema, job)
	return job, nil
}

func (c ComposerCandidates) previousOutputs() []View {
	result := []View{}
	add := func(id, title, kind, name string, value any, inferred bool) {
		result = append(result, View{"selector": []string{id, name}, "variable_selector": nil, "value_selector": nil, "node_id": id,
			"output": name, "name": title + "/" + name, "variable": nil, "key": nil, "node_title": title, "node_kind": kind, "value_type": value, "inferred": inferred})
	}
	for _, v := range c.Variables["sys"] {
		add("sys", "System", "system", v.Name, v.Type, true)
	}
	for _, id := range c.Graph.UpstreamNodes(c.Node) {
		data := c.Graph.nodes[id]
		title := cmp.Or(text(data["title"]), id)
		kind := cmp.Or(text(data["type"]), "unknown")
		if kind == "start" {
			for _, raw := range entries(data["variables"]) {
				v := obj(raw)
				if name := text(v["variable"]); name != "" {
					add(id, title, kind, name, v["type"], false)
				}
			}
			continue
		}
		if job := c.Jobs[id]; job != nil && kind == "agent" && text(data["version"]) == "2" && data["agent_node_kind"] == "dify_agent" {
			add(id, title, kind, "text", "string", false)
			if obj(job["output_routes"])["enabled"] == true {
				add(id, title, kind, "switch", "string", false)
			}
			for _, raw := range entries(job["declared_outputs"]) {
				v := obj(raw)
				add(id, title, kind, text(v["name"]), v["type"], false)
			}
			continue
		}
		for _, v := range c.Variables[id] {
			add(id, title, kind, v.Name, v.Type, true)
		}
	}
	return result
}

func (c AgentComposer) knowledgeChoices(labels map[string]View) []View {
	lists := []View{}
	k := obj(c.Soul["knowledge"])
	for _, raw := range entries(k["spaces"]) {
		v := obj(raw)
		lists = append(lists, View{"id": v["id"], "name": v["name"], "description": v["description"], "control_space_id": v["control_space_id"], "missing": v["is_missing"] == true, "datasets": []View{}, "missing_dataset_ids": []string{}})
	}
	for _, raw := range entries(k["sets"]) {
		set := obj(raw)
		missing := []string{}
		items := []View{}
		for _, entry := range entries(set["datasets"]) {
			ref := obj(entry)
			id := strings.TrimSpace(text(ref["id"]))
			if id == "" {
				continue
			}
			db := labels[id]
			if db == nil {
				missing = append(missing, id)
			}
			description := ref["description"]
			if text(db["description"]) != "" {
				description = db["description"]
			}
			items = append(items, View{"id": id, "name": cmp.Or(text(db["name"]), text(ref["name"]), id), "description": description, "missing": db == nil})
		}
		lists = append(lists, View{"id": set["id"], "name": set["name"], "description": set["description"], "datasets": items, "missing_dataset_ids": missing, "control_space_id": nil, "missing": false})
	}
	return lists
}

func (c ComposerCandidates) Response(labels map[string]View, tools []map[string]any) View {
	truncated := false
	capList := func(list []View) []View {
		if len(list) > composerCandidateLimit {
			truncated = true
			return list[:composerCandidateLimit]
		}
		return list
	}
	selections := func(raw any, enabledOnly bool) []View {
		list := []View{}
		for _, v := range entries(raw) {
			item := obj(v)
			if !enabledOnly || item["enabled"] == true {
				list = append(list, item)
			}
		}
		return list
	}
	choices := make([]View, len(tools))
	for i, tool := range tools {
		choices[i] = tool
	}
	soul := c.Composer.Soul
	allowed := View{"dify_tools": capList(choices), "cli_tools": capList(selections(obj(soul["tools"])["cli_tools"], true)),
		"knowledge_sets": capList(c.Composer.knowledgeChoices(labels)), "human_contacts": capList(selections(obj(soul["human"])["contacts"], false))}
	variant := "agent_app"
	job := View{"previous_node_outputs": []View{}, "declare_output_types": []string{}, "human_contacts": []View{}}
	if c.Node != "" {
		variant = "workflow"
		job["previous_node_outputs"] = capList(c.previousOutputs())
		job["declare_output_types"] = []string{"string", "number", "object", "array", "boolean", "file"}
		job["human_contacts"] = selections(c.Jobs[c.Node]["human_contacts"], false)
	}
	return View{"variant": variant, "allowed_node_job_candidates": job, "allowed_soul_candidates": allowed,
		"capabilities": View{"human_roster_available": false}, "truncated": truncated}
}
