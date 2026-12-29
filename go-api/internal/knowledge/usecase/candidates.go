package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

type candidate struct {
	domain.Point
	index    domain.Index
	keyword  bool
	external domain.Object
}

// Look up keyword, vector and external candidates without granting access to
// a file or emitting a citation. The final database read follows reranking.
func (s *Service) candidates(ctx context.Context, r domain.Search, k domain.Index, text, file string) ([]candidate, bool, error) {
	if k.Provider == "external" {
		if text == "" {
			return nil, false, nil
		}
		rows, err := s.externalCandidates(ctx, r, k)
		return rows, true, err
	}
	docs, err := s.Store.MatchDocuments(ctx, k, r.Filter)
	if err != nil || docs != nil && len(docs) == 0 {
		return nil, false, err
	}
	o, err := k.Options(nil)
	if err != nil {
		return nil, false, err
	}
	o.Filter = r.Filter
	if r.Mode == "direct" && r.TopK > 0 || r.Mode == "multiple" && k.Technique == "economy" {
		o.TopK = r.TopK
	}
	var rows []candidate
	if o.Method == "keyword_search" {
		if text == "" {
			return nil, false, nil
		}
		matches, err := s.keywordSearch(ctx, k, text, docs, o.TopK)
		if err != nil {
			return nil, false, err
		}
		hits, err := s.Store.Hits(ctx, k, matches, r.Filter)
		if err != nil {
			return nil, false, err
		}
		for _, h := range hits {
			p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: k.Dataset, Node: h.Segment, Document: h.Document, Type: "text"}, Content: domain.Text(h.Data["content"])}
			rows = append(rows, candidate{Point: p, index: k, keyword: true})
		}
		if r.Mode == "single" && o.Rerank != nil && len(rows) > 0 {
			rows, _, err = s.rerankCandidates(ctx, r.Caller, rows, text, file, o.Rerank, o.Threshold)
		}
		return rows, true, err
	}
	docs, err = s.Store.VectorDocuments(ctx, k, docs)
	if err != nil {
		return nil, false, err
	}
	points, err := s.vectorCandidates(ctx, r.Caller, k, docs, text, file, o)
	if err != nil {
		return nil, false, err
	}
	points, err = s.Store.VerifiedPoints(ctx, k, points, r.Filter)
	if err != nil {
		return nil, false, err
	}
	for _, p := range points {
		rows = append(rows, candidate{Point: p, index: k})
	}
	return rows, true, nil
}

func (s *Service) externalCandidates(ctx context.Context, r domain.Search, k domain.Index) ([]candidate, error) {
	if s.External == nil {
		return nil, domain.ErrRetrieval
	}
	target, err := s.Store.ExternalTarget(ctx, k.Tenant, k.Dataset)
	if err != nil {
		return nil, err
	}
	target.Query = r.Query
	if r.Mode == "direct" && r.TopK > 0 {
		target.Retrieval["top_k"] = r.TopK
	}
	if r.Filter != nil {
		data, err := json.Marshal(r.Filter)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &target.Filters); err != nil {
			return nil, err
		}
	}
	records, err := s.External.Retrieve(ctx, target)
	if err != nil {
		return nil, errors.Join(domain.ErrExternalRetrieval, err)
	}
	rows := make([]candidate, 0, len(records))
	for _, rec := range records {
		meta := domain.Object{}
		maps.Copy(meta, rec.Metadata)
		meta["dataset_id"], meta["dataset_name"], meta["title"] = k.Dataset, k.Name, nil
		if rec.Title != nil {
			meta["title"] = *rec.Title
		}
		p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: k.Dataset}, Content: rec.Content}
		if rec.Score != nil {
			p.Score = *rec.Score
		}
		rows = append(rows, candidate{Point: p, index: k, external: meta})
	}
	return rows, nil
}

func (s *Service) rerankCandidates(ctx context.Context, c domain.Caller, rows []candidate, text, file string, model *domain.Selection, threshold float64) ([]candidate, bool, error) {
	var docs []string
	images := &domain.RerankImages{Query: file, Documents: map[int]string{}, Load: func(ctx context.Context, id string) (string, error) { return s.imageData(ctx, c.Tenant, id) }}
	for i, v := range rows {
		docs = append(docs, v.Content)
		if v.Type == "image" {
			images.Documents[i] = v.Node
		}
	}
	if file == "" && len(images.Documents) == 0 {
		images = nil
	}
	ranked, err := s.rank(ctx, domain.RerankRequest{Caller: c, Query: cmp.Or(text, file), Model: model, Documents: docs, Images: images, TopN: len(rows), Threshold: &threshold})
	if err != nil || ranked.Unchanged {
		return rows, false, err
	}
	ordered := make([]candidate, 0, len(ranked.Docs))
	for _, sc := range ranked.Docs {
		v := rows[sc.Index]
		v.Score = sc.Score
		ordered = append(ordered, v)
	}
	return ordered, true, nil
}

func (s *Service) rankAcross(ctx context.Context, r domain.Search, indices []domain.Index, rows []candidate, text, file string) ([]candidate, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	var err error
	mixed := slices.ContainsFunc(indices, func(k domain.Index) bool { return k.Technique != indices[0].Technique })
	if len(indices) > 1 && r.Rerank && r.RerankMode != "weighted_score" && r.Reranker != nil {
		var ranked bool
		rows, ranked, err = s.rerankCandidates(ctx, r.Caller, rows, text, file, r.Reranker, r.ScoreThreshold)
		if err != nil || ranked {
			return rows, err
		}
	}
	if mixed {
		return nil, domain.Invalid("The configured reranking model is unavailable for knowledge bases with different indexing techniques.")
	}
	weighted := len(indices) > 1 && r.Rerank && r.RerankMode == "weighted_score" && indices[0].Technique == "high_quality"
	if text != "" && (indices[0].Technique == "economy" || weighted) {
		if weighted {
			rows = slices.DeleteFunc(rows, func(v candidate) bool { return v.Type == "image" })
		}
		docs := make([]string, len(rows))
		for i, v := range rows {
			docs[i] = v.Content
		}
		scores, err := keyword.Similarity(text, docs)
		if err != nil {
			return nil, err
		}
		for i, score := range scores {
			if weighted {
				score = r.Weights.Vector.Weight*rows[i].Score + r.Weights.Keyword.Weight*score
			}
			rows[i].Score = score
		}
	}
	return rows, nil
}
