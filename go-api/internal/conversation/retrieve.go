package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *Service) retrieve(ctx context.Context, g *generation, out *domain.DirectResult) (*knowledge.Result, error) {
	r, err := g.Search(g.mode)
	if err != nil || len(r.Datasets) == 0 {
		return nil, err
	}
	if s.Workflows.Knowledge == nil {
		return nil, knowledge.ErrRetrieval
	}
	if g.Mode == "completion" && g.Config.DatasetQuery != "" {
		g.Query = r.Query
	}
	result, err := s.Workflows.Knowledge.Retrieve(ctx, r)
	if err != nil {
		return nil, err
	}
	if g.Config.Sources.Enabled {
		addSources(out, r, result)
	}
	return &result, nil
}

func addSources(out *domain.DirectResult, r knowledge.Search, result knowledge.Result) {
	for _, item := range result.Sources {
		source := nodes.RetrievalSource(item)
		source["title"] = item["title"]
		if r.RetrieverFrom != "dev" {
			for _, key := range []string{"hit_count", "word_count", "segment_position", "index_node_hash"} {
				source[key] = nil
			}
		}
		out.Sources = append(out.Sources, source)
	}
}
