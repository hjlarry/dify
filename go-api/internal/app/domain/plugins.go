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
		if id, err := provider.ParseID(text(name)); err == nil {
			add(id.Plugin)
		}
	}
	tool := func(t map[string]any, agent bool) {
		kind := text(t["provider_type"])
		if kind == "" && agent {
			kind = text(t["type"])
		}
		if kind != "builtin" && kind != "plugin" && !(agent && kind == "") {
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
				} else {
					model(strategy)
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
	slices.Sort(ids)
	return ids
}
