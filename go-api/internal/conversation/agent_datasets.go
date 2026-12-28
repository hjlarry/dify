package conversation

import (
	"context"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (a *classicAgent) datasets(ctx context.Context) error {
	r, err := a.g.Search(a.g.mode)
	if err != nil || len(r.Datasets) == 0 {
		return err
	}
	store := a.service.Workflows.Knowledge
	accessible, err := store.RetrievalTools(ctx, r.Caller, r.Datasets)
	if err != nil {
		return err
	}
	for _, ds := range accessible {
		name := "dataset_" + strings.ReplaceAll(ds.Dataset, "-", "_")
		description := ds.Description
		if description == "" {
			description = "useful for when you want to answer queries about the " + ds.Name
		}
		description = strings.NewReplacer("\r", "", "\n", "").Replace(description)
		query := object{"type": "string", "description": "Query for the dataset to be used to retrieve the dataset."}
		parameters := object{"type": "object", "properties": object{"query": query}, "required": []string{"query"}}
		spec := knowledge.Search{Caller: r.Caller, Datasets: []string{ds.Dataset}, Mode: "direct", RetrieverFrom: r.RetrieverFrom, FilterMode: r.FilterMode, Filter: r.Filter, MetadataModel: r.MetadataModel}
		a.add(nodes.AgentFunction{Prompt: object{"name": name, "description": description, "parameters": parameters}, Labels: object{"en_US": ds.Name, "zh_Hans": ds.Name},
			Invoke: func(ctx context.Context, params any, emit func(provider.ToolMessage) error) (engine.Usage, error) {
				search := spec
				switch args := params.(type) {
				case object:
					search.Query, _ = args["query"].(string)
				case string:
					search.Query = args
				}
				text := "please input query"
				if search.Query != "" {
					result, err := store.Retrieve(ctx, search)
					if err != nil {
						return engine.Usage{}, err
					}
					text = result.Context
					if a.g.Config.Sources.Enabled {
						addSources(a.out, search, result)
					}
				}
				return engine.Usage{}, emit(provider.ToolMessage{Type: "text", Message: object{"text": text}})
			}})
	}
	return nil
}
