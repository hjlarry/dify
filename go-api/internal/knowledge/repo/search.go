package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Index(ctx context.Context, tenant, dataset string) (domain.Index, error) {
	r, err := sqlc.New(s.Pool).LegacySearchSettings(ctx, sqlc.LegacySearchSettingsParams{Tenant: tenant, Dataset: dataset})
	if err != nil {
		return domain.Index{}, missing(err, domain.ErrMissing)
	}
	return domain.Index{Tenant: tenant, Dataset: dataset, Name: r.Name, Description: value(r.Description), Technique: r.Technique, Provider: r.Provider,
		ModelProvider: r.EmbeddingProvider, Model: r.EmbeddingModel, Collection: r.Collection, KeywordNumber: int(value(r.KeywordNumber)), Multimodal: r.IsMultimodal, Retrieval: jsonObject(r.RetrievalModel)}, nil
}
func (s *Store) KeywordIndex(ctx context.Context, k domain.Index) (string, []byte, error) {
	r, err := sqlc.New(s.Pool).LegacyKeywordIndex(ctx, sqlc.LegacyKeywordIndexParams{Tenant: k.Tenant, Dataset: k.Dataset})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	return r.DataSourceType, []byte(r.KeywordTable), err
}

func matchDocuments(ctx context.Context, q *sqlc.Queries, k domain.Index, f *domain.Filter) ([]string, error) {
	if f == nil {
		return nil, nil
	}
	predicates, err := f.Predicates()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(predicates)
	if err != nil {
		return nil, err
	}
	ids, err := q.MatchMetadata(ctx, sqlc.MatchMetadataParams{Tenant: k.Tenant, Dataset: k.Dataset, Predicates: data, AnyOf: f.Logic == "or"})
	return list(ids), err
}
func (s *Store) MatchDocuments(ctx context.Context, k domain.Index, f *domain.Filter) ([]string, error) {
	return matchDocuments(ctx, sqlc.New(s.Pool), k, f)
}
func (s *Store) KeywordMatches(ctx context.Context, k domain.Index, nodes, documents []string, limit int) ([]domain.Match, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New(s.Pool).KeywordSegments(ctx, sqlc.KeywordSegmentsParams{Tenant: k.Tenant, Dataset: k.Dataset, Nodes: nodes, Filtered: documents != nil, Documents: list(documents), TopK: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Match, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.Match{Segment: r.ID, Document: r.Document})
	}
	return out, nil
}

// Re-read the current document and segment state in one snapshot after
// remote searches. A stale posting or foreign result cannot authorize data.
func (s *Store) Hits(ctx context.Context, k domain.Index, matches []domain.Match, filter *domain.Filter) ([]domain.Hit, error) {
	if len(matches) == 0 {
		return []domain.Hit{}, nil
	}
	out := make([]domain.Hit, 0, len(matches))
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		eligible, err := matchDocuments(ctx, q, k, filter)
		if err != nil {
			return err
		}
		allowed := map[string]bool{}
		for _, id := range eligible {
			allowed[id] = true
		}
		var ids, docs []string
		for _, m := range matches {
			if eligible == nil || allowed[m.Document] {
				ids = append(ids, m.Segment)
				docs = append(docs, m.Document)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		parents, err := q.HitDocuments(ctx, sqlc.HitDocumentsParams{Tenant: k.Tenant, Dataset: k.Dataset, Ids: docs})
		if err != nil {
			return err
		}
		documents := map[string]object{}
		for _, p := range parents {
			var metadata any
			if len(p.DocMetadata) > 0 {
				metadata = jsonObject(p.DocMetadata)
			}
			documents[p.ID] = object{"id": p.ID, "data_source_type": p.DataSourceType, "name": p.Name, "doc_type": p.DocType, "doc_metadata": metadata, "doc_form": p.DocForm}
		}
		rows, err := q.SegmentViews(ctx, sqlc.SegmentViewsParams{Tenant: k.Tenant, Dataset: k.Dataset, Ids: ids})
		if err != nil {
			return err
		}
		segments := map[string]object{}
		for _, r := range rows {
			if !r.Enabled || r.Status != "completed" {
				continue
			}
			view, err := segmentView(r)
			if err != nil {
				return err
			}
			segments[r.ID] = view
		}
		for _, m := range matches {
			doc, seg := documents[m.Document], segments[m.Segment]
			if doc == nil || seg == nil || seg["document_id"] != m.Document {
				continue
			}
			out = append(out, domain.Hit{Match: m, Data: seg, Parent: doc})
		}
		return nil
	})
	return out, err
}
