package domain

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

func AgentGenerationErrors(config map[string]any) []SettingError {
	if config["agent_node_kind"] != "dify_agent" && fmt.Sprint(config["version"]) != "2" && obj(config["agent_binding"])["binding_type"] != "roster_agent" {
		return nil
	}
	data := map[string]any{"title": "Workspace Agent"}
	maps.Copy(data, config)
	data["type"] = "agent"
	if ExternalNode(data) {
		if _, err := ParseExternalJob(data); err != nil {
			return []SettingError{{[]any{}, "value_error"}}
		}
		return settingErrors(externalNodeValidator().schema, data)
	}
	validator := nodeValidators[NodeType{"agent", "2"}]()
	found := settingErrors(validator.schema, data)
	if len(found) == 0 {
		if loc := invalidRoute(obj(data["agent_output_routes"])); loc != nil {
			found = append(found, SettingError{append([]any{"agent_output_routes"}, loc...), "value_error"})
		} else if data["version"] != "2" {
			found = append(found, SettingError{[]any{}, "value_error"})
		}
	}
	slices.SortStableFunc(found, func(a, b SettingError) int {
		if len(a.Location) == 0 || len(b.Location) == 0 {
			return cmp.Compare(len(a.Location), len(b.Location))
		}
		return cmp.Compare(validator.order[text(a.Location[0])], validator.order[text(b.Location[0])])
	})
	job := agentGenerationJob(data)
	// Normalize on a private copy. Builder checks must not write defaults
	// into a configuration returned to the editor.
	invalid := !normalizeNodeJob(job)
	issues := settingErrors(composerValidator().Properties["node_job"], job)
	if invalid && len(issues) == 0 {
		path := []any{"declared_outputs"}
		if loc := invalidRoute(obj(job["output_routes"])); loc != nil {
			path = append([]any{"output_routes"}, loc...)
		} else {
			for i, v := range entries(job["declared_outputs"]) {
				if !normalizeOutput(obj(v)) {
					path = append(path, i)
					break
				}
			}
		}
		issues = append(issues, SettingError{path, "value_error"})
	}
	return append(found, issues...)
}

func agentGenerationJob(data map[string]any) map[string]any {
	job := map[string]any{}
	if v, ok := data["agent_declared_outputs"]; ok {
		job["declared_outputs"] = v
	}
	if v, ok := data["agent_output_routes"]; ok {
		job["output_routes"] = v
	}
	raw, _ := json.Marshal(job)
	var clone map[string]any
	_ = json.Unmarshal(raw, &clone)
	return clone
}

// DeclaresAgentOutput follows caller declarations, not the Agent's private
// configuration. A scalar or array is never traversed as an object.
func DeclaresAgentOutput(data map[string]any, parts []string) bool {
	if ExternalNode(data) {
		job, err := ParseExternalJob(data)
		if err != nil {
			return false
		}
		fields := job.Fields
		for i, name := range parts {
			k := slices.IndexFunc(fields, func(f ExternalOutput) bool { return f.Name == name })
			if k < 0 {
				return false
			}
			if i == len(parts)-1 {
				return true
			}
			fields = fields[k].Children
		}
		return false
	}
	if len(parts) == 0 || data["type"] != "agent" || fmt.Sprint(data["version"]) != "2" || data["agent_node_kind"] != "dify_agent" {
		return false
	}
	job := agentGenerationJob(data)
	if !normalizeNodeJob(job) || composerValidator().Properties["node_job"].Validate(job) != nil {
		return false
	}
	if len(parts) == 1 && (parts[0] == "text" || parts[0] == "switch" && obj(job["output_routes"])["enabled"] == true) {
		return true
	}
	outputs := entries(job["declared_outputs"])
	for i, name := range parts {
		index := slices.IndexFunc(outputs, func(x any) bool { return obj(x)["name"] == name })
		if index < 0 {
			return false
		}
		if i == len(parts)-1 {
			return true
		}
		v := obj(outputs[index])
		if v["type"] != "object" {
			return false
		}
		outputs = entries(v["children"])
	}
	return false
}
