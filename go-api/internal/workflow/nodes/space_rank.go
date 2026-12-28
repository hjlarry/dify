package nodes

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type candidate struct {
	item       knowledge.SpaceItem
	space, pos int
	score      float64
}

func (c candidate) text() string {
	if t := strings.TrimSpace(c.item.Text); t != "" {
		return t
	}
	var path []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			path = append(path, s)
		}
	}
	switch raw := c.item.Citation["section_path"].(type) {
	case []any:
		for _, item := range raw {
			if s, ok := item.(string); ok {
				add(s)
			}
		}
	case []string:
		for _, s := range raw {
			add(s)
		}
	}
	if len(path) > 0 {
		return strings.Join(path, " / ")
	}
	return c.item.Node
}

func candidates(results []knowledge.SpaceResult, n int) ([]candidate, error) {
	var pool []candidate
	for pos := 0; len(pool) < n; pos++ {
		before := len(pool)
		for i, result := range results {
			if pos >= len(result.Items) {
				continue
			}
			item := result.Items[pos]
			if item.Node == "" || item.Citation == nil || math.IsInf(item.Score, 0) || math.IsNaN(item.Score) {
				return nil, spaceContract("Invalid KnowledgeFS retrieval item")
			}
			pool = append(pool, candidate{item: item, space: i, pos: pos, score: item.Score})
			if len(pool) == n {
				break
			}
		}
		if before == len(pool) {
			break
		}
	}
	return pool, nil
}

func durationMS(start time.Time) float64 { return math.Round(float64(time.Since(start))/1000) / 1000 }

func (c spaceConfig) merge(ctx context.Context, rt RetrievalRuntime, query string, results []knowledge.SpaceResult) ([]engine.Fields, engine.Fields, error) {
	pool, err := candidates(results, min(100, c.TopN*4))
	if err != nil {
		return nil, nil, err
	}
	meta := engine.Fields{"applied": false, "candidate_count": len(pool), "duration_ms": 0.0, "output_count": 0, "score_threshold": nil, "source": "system-default", "top_k": c.TopN}
	if c.Threshold != nil {
		meta["score_threshold"] = *c.Threshold
	}
	if c.Reranker != nil {
		meta["source"] = "custom"
	}
	if len(pool) == 0 {
		return []engine.Fields{}, meta, nil
	}
	scored := pool
	if query == "" {
		meta["reason"] = "image_only_query"
	} else {
		if rt.Rerank == nil {
			return nil, nil, spaceError("Workflow rerank model is not configured or is unavailable")
		}
		docs := make([]string, len(pool))
		for i, row := range pool {
			docs[i] = row.text()
		}
		selection, err := c.Reranker.selection()
		if err != nil {
			return nil, nil, err
		}
		start := time.Now()
		ranking, err := rt.Rerank(ctx, knowledge.RerankRequest{Caller: rt.Caller, Query: query, Documents: docs, TopN: min(c.TopN, len(pool)), Threshold: c.Threshold, Model: selection})
		if err != nil {
			return nil, nil, err
		}
		meta["applied"], meta["duration_ms"], meta["model"], meta["provider"] = true, durationMS(start), ranking.Model.Model, ranking.Model.Provider
		scored = make([]candidate, 0, len(ranking.Docs))
		seen := make(map[int]bool)
		for _, rank := range ranking.Docs {
			if rank.Index < 0 || rank.Index >= len(pool) || seen[rank.Index] {
				return nil, nil, spaceContract("Workflow rerank model returned invalid document indices")
			}
			if math.IsInf(rank.Score, 0) || math.IsNaN(rank.Score) {
				return nil, nil, spaceContract("Workflow rerank model returned a non-finite score")
			}
			seen[rank.Index] = true
			candidate := pool[rank.Index]
			candidate.score = rank.Score
			scored = append(scored, candidate)
		}
	}
	slices.SortFunc(scored, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.space, b.space), cmp.Compare(a.pos, b.pos), strings.Compare(a.item.Node, b.item.Node))
	})
	output := make([]engine.Fields, 0, min(len(scored), c.TopN))
	for _, row := range scored {
		if len(output) == c.TopN || c.Threshold != nil && row.score < *c.Threshold {
			break
		}
		output = append(output, row.source(c.Spaces[row.space]))
	}
	meta["output_count"] = len(output)
	return output, meta, nil
}

func (c candidate) source(space string) engine.Fields {
	item := c.item
	ref := item.Citation
	asset := ref["document_asset_id"]
	title := ref["document_title"]
	if title == nil || title == "" {
		title = asset
	}
	doc := ref["logical_document_id"]
	if doc == nil || doc == "" {
		doc = asset
	}
	name := ref["knowledge_space_name"]
	if name == nil || name == "" {
		name = space
	}
	citation := engine.Fields{"document_id": doc}
	for _, k := range []string{"artifact_hash", "document_asset_id", "document_version", "logical_document_id", "logical_document_revision", "section_path"} {
		citation[k] = ref[k]
	}
	for _, k := range []string{"page_number", "start_offset", "end_offset"} {
		if ref[k] != nil {
			citation[k] = ref[k]
		}
	}
	return engine.Fields{"content": item.Text, "title": title, "metadata": engine.Fields{
		"citation": citation, "node_id": item.Node, "projection_ids": item.Projections, "score": c.score, "space_score": item.Score,
		"sources": item.Sources, "space_id": space, "_source": "knowledge", "dataset_id": space, "dataset_name": name,
		"document_id": doc, "document_asset_id": asset, "document_name": title, "document_revision": ref["logical_document_revision"],
		"document_version": ref["document_version"], "data_source_type": "knowledge_fs", "segment_id": item.Node, "retriever_from": "workflow",
		"segment_word_count": utf8.RuneCountInString(item.Text), "segment_index_node_hash": ref["artifact_hash"], "page": ref["page_number"],
	}}
}

func (c spaceConfig) metrics(responses []knowledge.SpaceResult, ranking engine.Fields, start time.Time) engine.Fields {
	flags, modes := []string{}, []string{}
	rows := make([]any, len(responses))
	counts := engine.Fields{}
	for i, r := range responses {
		if !slices.Contains(modes, r.Mode) {
			modes = append(modes, r.Mode)
		}
		for _, flag := range r.Metrics.Flags {
			if !slices.Contains(flags, flag) {
				flags = append(flags, flag)
			}
		}
		counts[c.Spaces[i]] = len(r.Items)
		rows[i] = engine.Fields{"candidate_count": len(r.Items), "control_space_id": c.Spaces[i], "mode": r.Mode, "degradation_flags": append([]string{}, r.Metrics.Flags...), "total_ms": r.Metrics.TotalMS, "trace_id": r.Trace}
	}
	mode := "mixed"
	if len(modes) == 1 {
		mode = modes[0]
	}
	return engine.Fields{"candidate_counts": counts, "degradation_flags": flags, "effective_modes": modes, "mode": mode, "per_space": rows, "requested_mode": cmp.Or(c.Mode, "space-default"), "total_ms": durationMS(start), "workflow_rerank": ranking}
}

var spaceLayout = engine.ObjectLayout{
	Keys: []string{"content", "title", "metadata"},
	Children: map[string]engine.ObjectLayout{
		"metadata": {Keys: []string{"citation", "node_id", "projection_ids", "score", "space_score", "sources", "space_id", "_source", "dataset_id", "dataset_name", "document_id", "document_asset_id", "document_name", "document_revision", "document_version", "data_source_type", "segment_id", "retriever_from", "segment_word_count", "segment_index_node_hash", "page"}, Children: map[string]engine.ObjectLayout{
			"citation": {Keys: []string{"artifact_hash", "document_id", "document_asset_id", "document_version", "logical_document_id", "logical_document_revision", "section_path", "page_number", "start_offset", "end_offset"}},
		}},
	},
}
