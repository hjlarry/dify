package usecase

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) Retrieve(ctx context.Context, r domain.Search) (domain.Result, error) {
	empty := domain.Result{Sources: []domain.Object{}}
	if r.Mode != "direct" && r.Mode != "multiple" && r.Mode != "single" || r.Mode == "direct" && len(r.Datasets) != 1 || r.Mode == "multiple" && r.TopK <= 0 || r.TopK > math.MaxInt32 {
		return empty, domain.Invalid("Invalid retrieval configuration.")
	}
	indices, err := s.retrievalIndexes(ctx, r.Caller, r.Datasets, true)
	if err != nil || len(indices) == 0 || r.Query == "" && len(r.Attachments) == 0 {
		return empty, err
	}
	r.Attachments, err = domain.UniqueIDs(r.Attachments)
	if err != nil {
		return empty, err
	}
	for _, id := range r.Attachments {
		u, err := s.Files.Store.Upload(ctx, r.Caller.Tenant, id)
		if err != nil || r.Caller.Role == "end-user" && (u.Actor != r.Caller.User || strings.ReplaceAll(u.Role, "_", "-") != "end-user") {
			return empty, domain.ErrFile
		}
	}
	var usage domain.Object
	switch r.FilterMode {
	case "automatic":
		r.Filter, usage, err = s.automaticFilter(ctx, r, indices)
		if err != nil {
			return empty, err
		}
	case "", "disabled":
		r.Filter = nil
	case "manual":
		if r.Filter != nil {
			if _, err = r.Filter.Predicates(); err != nil {
				return empty, err
			}
		}
	default:
		return empty, domain.Invalid("Invalid metadata filtering mode.")
	}
	if r.Mode == "single" {
		var routed domain.Object
		indices, routed, err = s.selectIndex(ctx, r, indices)
		if err != nil {
			return empty, err
		}
		usage, err = plusUsage(usage, routed)
		if err != nil || len(indices) == 0 {
			empty.Usage = usage
			return empty, err
		}
	}
	out, err := s.retrieveSelected(ctx, r, indices)
	out.Usage = usage
	return out, err
}

func validateCombination(r domain.Search, indices []domain.Index) error {
	first := indices[0]
	weights := r.Rerank && r.RerankMode == "weighted_score"
	if weights && r.Weights == nil {
		return domain.Invalid("weights is required for weighted score reranking")
	}
	for _, k := range indices {
		if k.Technique != first.Technique && (!r.Rerank || weights || r.Reranker == nil) {
			return domain.Invalid("The configured knowledge base list have different indexing technique, please set reranking model.")
		}
		if weights && first.Technique == "high_quality" && (k.Model != first.Model || k.ModelProvider != first.ModelProvider || k.Model == "" || k.ModelProvider == "") {
			return domain.Invalid("The configured knowledge base list have different embedding model, please set reranking model.")
		}
	}
	return nil
}

func (s *Service) retrieveSelected(ctx context.Context, r domain.Search, indices []domain.Index) (domain.Result, error) {
	empty := domain.Result{Sources: []domain.Object{}}
	limit := r.TopK
	if r.Mode == "multiple" {
		if err := validateCombination(r, indices); err != nil {
			return empty, err
		}
	} else if r.Mode == "single" || limit <= 0 {
		o, err := indices[0].Options(nil)
		if err != nil {
			return empty, err
		}
		limit = o.TopK
	}
	var items []domain.Object
	if r.Query != "" {
		items = append(items, domain.Object{"content_type": "text_query", "content": r.Query})
	}
	for _, id := range r.Attachments {
		items = append(items, domain.Object{"content_type": "image_query", "content": id})
	}
	var all []candidate
	indexed := map[[2]string]bool{}
	var ids []string
	for _, k := range indices {
		ids = append(ids, k.Dataset)
	}
	record := r.Mode == "multiple"
	for _, item := range items {
		text, file := "", ""
		if item["content_type"] == "text_query" {
			text = r.Query
		} else {
			file = domain.Text(item["content"])
		}
		rows, searched, err := s.searchIndices(ctx, r, indices, text, file)
		if err != nil {
			return empty, err
		}
		record = record || searched
		if r.Mode == "multiple" {
			rows, err = s.rankAcross(ctx, r, indices, rows, text, file)
			if err != nil {
				return empty, err
			}
		}
		for _, v := range rows {
			if v.external == nil {
				key := [2]string{v.Dataset, v.Node}
				if indexed[key] {
					continue
				}
				indexed[key] = true
			}
			if r.Mode == "multiple" && v.Score < r.ScoreThreshold {
				continue
			}
			all = append(all, v)
		}
	}
	if !record {
		return empty, nil
	}
	role, err := s.Store.RetrievalRole(ctx, r.Caller)
	if err != nil {
		return empty, err
	}
	for _, id := range ids {
		if err = s.checkRetrievalAccess(ctx, r.Caller, role, id); err != nil {
			return empty, err
		}
	}
	out, segments, err := s.citations(ctx, r, indices, all, limit)
	if err != nil {
		return empty, err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return empty, err
	}
	if err = s.Store.RecordRetrieval(ctx, r.Caller, ids, segments, string(raw)); err != nil {
		return empty, err
	}
	return out, nil
}

func (s *Service) searchIndices(ctx context.Context, r domain.Search, indices []domain.Index, text, file string) ([]candidate, bool, error) {
	if r.Mode != "multiple" {
		return s.candidates(ctx, r, indices[0], text, file)
	}
	// One backend can be temporarily unavailable without losing candidates
	// from the others. Preserve configured order for equal scores.
	rows := make([][]candidate, len(indices))
	g, work := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for i, k := range indices {
		g.Go(func() error {
			v, _, err := s.candidates(work, r, k, text, file)
			if err == nil {
				rows[i] = v
			}
			return work.Err()
		})
	}
	if err := g.Wait(); err != nil {
		return nil, false, err
	}
	return slices.Concat(rows...), true, nil
}
