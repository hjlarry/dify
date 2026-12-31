package domain

import (
	"context"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type PluginDependencies interface {
	InstalledPlugins(ctx context.Context, tenant string, ids []string) ([]map[string]any, error)
	LatestPlugins(ctx context.Context, ids []string) ([]map[string]any, error)
	MissingPlugins(ctx context.Context, tenant string, deps []map[string]any) ([]map[string]any, error)
}

// PluginIDs inspects only fields that identify an installed plugin. In
// particular an API, MCP or workflow tool ID is not a marketplace plugin.
func (d Document) PluginIDs() []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if provider.ValidPluginID(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	model := func(name any) {
		if id, err := provider.ModelID(text(name)); err == nil {
			add(id.Plugin)
		}
	}
	tool := func(t map[string]any, agent bool) {
		kind := text(t["provider_type"])
		if kind == "" && agent {
			kind = text(t["type"])
		}
		if kind != "builtin" && kind != "plugin" && (!agent || kind != "") {
			return
		}
		if id := text(t["plugin_id"]); id != "" {
			add(id)
			return
		}
		for _, k := range []string{"provider_id", "provider_name", "provider"} {
			name := text(t[k])
			if name == "" {
				continue
			}
			if strings.Count(name, "/") == 1 {
				add(name)
			} else if id, err := provider.ToolID(name); err == nil {
				add(id.Plugin)
			}
			return
		}
	}
	if d.Workflow == nil {
		model(obj(d.Model["model"])["provider"])
		datasets, _ := obj(obj(d.Model["dataset_configs"])["datasets"])["datasets"].([]any)
		for _, entry := range datasets {
			rerank := obj(obj(entry)["reranking_model"])
			model(obj(rerank["reranking_provider_name"])["provider"])
		}
		tools, _ := obj(d.Model["agent_mode"])["tools"].([]any)
		for _, t := range tools {
			tool(obj(t), false)
		}
	} else {
		env := map[string]any{}
		for _, v := range d.Workflow.Environment {
			if v.Type == "llm" {
				env[v.Name] = v.Value
			}
		}
		nodes, _ := d.Workflow.Graph["nodes"].([]any)
		for _, n := range nodes {
			data := obj(obj(n)["data"])
			switch data["type"] {
			case "trigger-plugin":
				add(text(data["plugin_id"]))
			case "tool":
				tool(data, false)
			case "llm", "parameter-extractor", "question-classifier":
				name := text(obj(data["model"])["provider"])
				if selector, ok := data["model_selector"].([]any); data["type"] == "llm" && ok && len(selector) == 2 && selector[0] == "env" {
					if ref := text(obj(env[text(selector[1])])["provider"]); ref != "" {
						name = ref
					}
				}
				model(name)
			case "knowledge-retrieval":
				switch data["retrieval_mode"] {
				case "single":
					model(obj(obj(data["single_retrieval_config"])["model"])["provider"])
				case "multiple":
					config := obj(data["multiple_retrieval_config"])
					if config["reranking_mode"] == "weighted_score" {
						model(obj(obj(config["weights"])["vector_setting"])["embedding_provider_name"])
					} else {
						rerank := obj(config["reranking_model"])
						if name := text(rerank["provider"]); name != "" {
							model(name)
						} else {
							model(rerank["reranking_provider_name"])
						}
					}
				}
			case "agent":
				if data["agent_node_kind"] == "dify_agent" {
					continue
				}
				strategy := text(data["agent_strategy_provider_name"])
				if strings.Count(strategy, "/") == 1 {
					add(strategy)
				} else if id, err := provider.ParseID(strategy); err == nil {
					add(id.Plugin)
				}
				for _, param := range obj(data["agent_parameters"]) {
					list, _ := obj(param)["value"].([]any)
					for _, t := range list {
						tool(obj(t), true)
					}
				}
			}
		}
	}
	for _, raw := range d.Agents {
		pkg, ok := raw.(AgentPackage)
		if !ok {
			pkg.Soul = obj(obj(raw)["soul"])
		}
		plugins, err := pkg.PluginIDs()
		if err == nil {
			for _, id := range plugins {
				add(id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// An Agent's published definitions identify the plugins. Workspace tool,
// dataset, model credential and resource IDs must never be sent as plugin IDs.
func (p AgentPackage) PluginIDs() ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	var invalid error
	add := func(id provider.ID, err error) {
		if err != nil {
			invalid = ErrInvalid
			return
		}
		if !seen[id.Plugin] {
			ids = append(ids, id.Plugin)
			seen[id.Plugin] = true
		}
	}
	model := func(v any, key string) {
		if m := obj(v); m != nil {
			add(provider.ModelID(text(m[key])))
		}
	}
	model(p.Soul["model"], "model_provider")
	suggested := obj(obj(p.Soul["app_features"])["suggested_questions_after_answer"])
	model(suggested["model"], "provider")
	for _, raw := range entries(obj(p.Soul["tools"])["dify_tools"]) {
		tool := obj(raw)
		id := text(tool["provider_id"])
		if id == "" && text(tool["plugin_id"]) != "" && text(tool["provider"]) != "" {
			id = text(tool["plugin_id"]) + "/" + text(tool["provider"])
		}
		if id != "" {
			add(provider.ToolID(id))
		}
	}
	for _, raw := range entries(obj(p.Soul["knowledge"])["sets"]) {
		set := obj(raw)
		r := obj(set["retrieval"])
		switch {
		case r["mode"] == "single":
			model(r["model"], "provider")
		case r["reranking_enable"] == true && r["reranking_mode"] == "reranking_model":
			model(r["reranking_model"], "provider")
		case r["reranking_enable"] == true && r["reranking_mode"] == "weighted_score":
			if name := text(obj(obj(r["weights"])["vector_setting"])["embedding_provider_name"]); name != "" {
				add(provider.ModelID(name))
			}
		}
		filter := obj(set["metadata_filtering"])
		if filter["mode"] == "automatic" {
			model(filter["metadata_model_config"], "provider")
		}
	}
	if invalid != nil {
		return nil, invalid
	}
	return ids, nil
}

func ValidateDependencies(deps []map[string]any) error {
	for _, d := range deps {
		var fields []string
		switch d["type"] {
		case "marketplace":
			fields = []string{"marketplace_plugin_unique_identifier"}
		case "github":
			fields = []string{"github_plugin_unique_identifier", "repo", "version", "package"}
		case "package":
			fields = []string{"plugin_unique_identifier"}
		default:
			return Invalid("Invalid plugin dependency.")
		}
		values, _ := d["value"].(map[string]any)
		for _, k := range fields {
			if v, ok := values[k].(string); !ok || strings.TrimSpace(v) == "" {
				return Invalid("Invalid plugin dependency.")
			}
		}
	}
	return nil
}
