package domain

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func safeSelector(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			k = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "-", ""), "_", ""))
			switch k {
			case "authorization", "credential", "credentials", "secretkey", "secretcode", "token", "controlspaceid":
				return false
			}
			for _, suffix := range []string{"secret", "password", "apikey", "accesstoken", "refreshtoken", "privatekey"} {
				if strings.HasSuffix(k, suffix) {
					return false
				}
			}
			if !safeSelector(child) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !safeSelector(child) {
				return false
			}
		}
	}
	return true
}

func rejectSecret(value any, path string) error {
	switch v := value.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			child := v[k]
			next := path + "." + k
			switch strings.ReplaceAll(strings.ToLower(k), "-", "_") {
			case "api_key", "apikey", "authorization", "password", "secret", "secret_key":
				if text(child) != "" {
					return identity.Reject(400, "plaintext_secret_not_allowed_error", "Plaintext secret is not allowed at "+next)
				}
			}
			if err := rejectSecret(child, next); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range v {
			if err := rejectSecret(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *AgentComposer) validateTools(save bool) error {
	tools := obj(c.Soul["tools"])
	for _, raw := range entries(tools["dify_tools"]) {
		t := obj(raw)
		if text(t["provider_id"]) == "" && (text(t["plugin_id"]) == "" || text(t["provider"]) == "") {
			return ErrInvalid
		}
		if t["max_calls_per_run"] != nil && t["tool_name"] == nil || t["name"] != nil && t["name"] != t["tool_name"] {
			return ErrInvalid
		}
		if t["credential_type"] != "unauthorized" && text(obj(t["credential_ref"])["id"]) == "" && t["provider_type"] != "api" && t["provider_type"] != "workflow" {
			return ErrInvalid
		}
		params := obj(t["runtime_parameters"])
		if t["provider_type"] == "builtin" && t["provider_id"] == "knowledge_fs" && t["tool_name"] == "create_research_task" && obj(params["resource"]) != nil {
			return ErrInvalid
		}
		if err := rejectSecret(params, "agent_soul.tools.dify_tools.runtime_parameters"); err != nil {
			return err
		}
		for _, param := range params {
			if id, ok := obj(param)["app_id"].(string); ok {
				parsed, err := uuid.Parse(id)
				if err != nil {
					return ErrToolApplication
				}
				if !slices.Contains(c.ToolApps, parsed.String()) {
					c.ToolApps = append(c.ToolApps, parsed.String())
				}
			}
		}
	}
	if save {
		used := map[string]bool{}
		for _, raw := range entries(tools["cli_tools"]) {
			used[text(obj(raw)["id"])] = true
		}
		for _, raw := range entries(tools["cli_tools"]) {
			t := obj(raw)
			if text(t["id"]) != "" {
				continue
			}
			for {
				id := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
				if !used[id] {
					t["id"] = id
					used[id] = true
					break
				}
			}
		}
	}
	return nil
}

func (c *AgentComposer) normalizeKnowledge() error {
	spec := obj(c.Soul["knowledge"])
	var spaces, sets []knowledge.Object
	for _, raw := range entries(spec["spaces"]) {
		v := obj(raw)
		var b knowledge.SpaceBinding
		b.ID, b.Control, b.Name = text(v["id"]), text(v["control_space_id"]), text(v["name"])
		if !b.Normalize() {
			return ErrInvalid
		}
		v["id"], v["name"], v["control_space_id"] = b.ID, b.Name, b.Control
		if v["is_missing"] != true {
			c.Spaces = append(c.Spaces, b.Control)
		}
		// Missing portable references still reserve their ID and alias.
		spaces = append(spaces, knowledge.Object{"id": b.ID, "name": b.Name, "control_space_id": b.Control})
	}
	ids, names := map[string]bool{}, map[string]bool{}
	datasets := map[string]bool{}
	for _, raw := range entries(spec["sets"]) {
		v := obj(raw)
		id, name := strings.TrimSpace(text(v["id"])), strings.TrimSpace(text(v["name"]))
		if id == "" || name == "" || ids[id] || names[strings.ToLower(name)] || len(entries(v["datasets"])) == 0 {
			return ErrInvalid
		}
		ids[id], names[strings.ToLower(name)] = true, true
		v["id"], v["name"] = id, name
		seen := map[string]bool{}
		for _, raw := range entries(v["datasets"]) {
			dataset := strings.TrimSpace(text(obj(raw)["id"]))
			if dataset == "" || seen[dataset] {
				return ErrInvalid
			}
			seen[dataset] = true
			if !datasets[dataset] {
				c.Datasets = append(c.Datasets, dataset)
				datasets[dataset] = true
			}
		}
		sets = append(sets, v)
	}
	if _, err := knowledge.AgentSpaces(spaces, sets); err != nil {
		return ErrInvalid
	}
	return nil
}
