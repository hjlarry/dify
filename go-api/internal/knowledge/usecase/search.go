package usecase

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

type SearchStore interface {
	RetrievalRole(context.Context, domain.Caller) (string, error)
	KnowledgeRequests(context.Context, string) (int64, error)
	Available(context.Context, string, []string) ([]string, error)
	RecordRetrieval(context.Context, domain.Caller, []string, []string, string) error
	Index(context.Context, string, string) (domain.Index, error)
	KeywordIndex(context.Context, domain.Index) (string, []byte, error)
	MatchDocuments(context.Context, domain.Index, *domain.Filter) ([]string, error)
	VectorDocuments(context.Context, domain.Index, []string) ([]string, error)
	VerifiedPoints(context.Context, domain.Index, []domain.Point, *domain.Filter) ([]domain.Point, error)
	VectorHits(context.Context, domain.Index, []domain.Point, *domain.Filter) ([]domain.Hit, error)
	KeywordMatches(context.Context, domain.Index, []string, []string, int) ([]domain.Match, error)
	Hits(context.Context, domain.Index, []domain.Match, *domain.Filter) ([]domain.Hit, error)
}

func (s *Service) keywordTable(ctx context.Context, k domain.Index) (keyword.Table, string, error) {
	storage, data, err := s.Store.KeywordIndex(ctx, k)
	if err != nil {
		return nil, "", err
	}
	if storage != "" && storage != "database" {
		data, err = s.Files.Objects.Read(ctx, keyword.ObjectKey(k.Tenant, k.Dataset), 1<<30)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
	}
	t, err := keyword.Decode(data)
	return t, storage, err
}
func (s *Service) keywordSearch(ctx context.Context, k domain.Index, query string, documents []string, limit int) ([]domain.Match, error) {
	table, _, err := s.keywordTable(ctx, k)
	if err != nil || len(table) == 0 {
		return nil, err
	}
	terms, err := keyword.Extract(query, 10)
	if err != nil {
		return nil, err
	}
	return s.Store.KeywordMatches(ctx, k, table.Candidates(terms), documents, limit)
}

func (s *Service) search(ctx context.Context, caller domain.Caller, k domain.Index, query string, attachments []string, opts domain.Options) ([]domain.Hit, bool, error) {
	documents, err := s.Store.MatchDocuments(ctx, k, opts.Filter)
	if err != nil {
		return nil, false, err
	}
	if documents != nil && len(documents) == 0 {
		return []domain.Hit{}, false, nil
	}
	if opts.Method != "keyword_search" {
		hits, err := s.vectorSearch(ctx, caller, k, query, attachments, documents, opts)
		return hits, true, err
	}
	matches, err := s.keywordSearch(ctx, k, query, documents, opts.TopK)
	if err != nil {
		return nil, false, err
	}
	hits, err := s.Store.Hits(ctx, k, matches, opts.Filter)
	return hits, true, err
}

func (s *Service) records(ctx context.Context, tenant string, hits []domain.Hit) ([]domain.Object, error) {
	segments := make([]domain.Object, len(hits))
	for i, h := range hits {
		segments[i] = h.Data
	}
	if err := s.Files.SignContent(ctx, tenant, segments); err != nil {
		return nil, err
	}
	records := make([]domain.Object, 0, len(hits))
	for _, h := range hits {
		seg := h.Data
		keys, _ := seg["keywords"].([]string)
		if keys == nil {
			seg["keywords"] = []string{}
		}
		delete(h.Parent, "doc_form")
		seg["document"] = h.Parent
		files := []domain.Object{}
		var extra []domain.Object
		attachments, _ := seg["attachments"].([]domain.Object)
		for _, file := range attachments {
			file["extension"] = "." + strings.TrimPrefix(domain.Text(file["extension"]), ".")
			if slices.Contains(h.Files, domain.Text(file["id"])) {
				files = append(files, file)
			} else if h.Summary != "" {
				extra = append(extra, file)
			}
		}
		if len(extra) > 0 {
			slices.SortFunc(extra, func(a, b domain.Object) int { return cmp.Compare(domain.Text(a["id"]), domain.Text(b["id"])) })
			slots := max(0, s.Files.Limits.Attachments-len(files))
			files = append(files, extra[:min(slots, len(extra))]...)
		}
		for _, field := range []string{"attachments", "child_chunks", "summary", "updated_at", "updated_by"} {
			delete(seg, field)
		}
		children := h.Children
		if children == nil {
			children = []domain.Object{}
		}
		var summary any
		if h.Summary != "" {
			summary = h.Summary
		}
		records = append(records, domain.Object{"segment": seg, "score": h.Score, "child_chunks": children, "files": files, "summary": summary, "tsne_position": nil})
	}
	return records, nil
}

func (s *Service) HitTest(ctx context.Context, a domain.Scope, req domain.HitRequest) (domain.Object, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	k, err := s.Store.Index(ctx, a.Tenant, a.Dataset)
	if err != nil {
		return nil, err
	}
	query := *req.Query
	if k.Provider == "external" {
		return s.externalHit(ctx, a, query, req.External, domain.Child(req.Model["metadata_filtering_conditions"]), false)
	}
	opts, err := k.Options(req.Model)
	if err != nil {
		return nil, err
	}
	if len(req.Attachments) > 0 {
		req.Attachments, err = domain.UniqueIDs(req.Attachments)
		if err != nil {
			return nil, err
		}
		allowed, _, err := s.Files.Store.ContentGrants(ctx, a.Tenant, req.Attachments, nil)
		if err != nil {
			return nil, err
		}
		if len(allowed) != len(req.Attachments) {
			return nil, domain.ErrFile
		}
	}
	hits, record, err := s.search(ctx, domain.Caller{Tenant: a.Tenant, User: a.Account, Role: "account"}, k, query, req.Attachments, opts)
	if err != nil {
		return nil, err
	}
	records, err := s.records(ctx, a.Tenant, hits)
	if err != nil {
		return nil, err
	}
	if record {
		var queries []domain.Object
		if query != "" {
			queries = append(queries, domain.Object{"content_type": "text_query", "content": query})
		}
		for _, id := range req.Attachments {
			queries = append(queries, domain.Object{"content_type": "image_query", "content": id})
		}
		raw, err := json.Marshal(queries)
		if err != nil {
			return nil, err
		}
		if err = s.Store.RecordQuery(ctx, a, string(raw)); err != nil {
			return nil, err
		}
	}
	return domain.Object{"query": domain.Object{"content": query}, "records": records}, nil
}
