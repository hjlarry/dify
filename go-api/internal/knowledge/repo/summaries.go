package repo

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) GenerateSummary(ctx context.Context, a domain.Scope, documents []string) error {
	ids, err := domain.UniqueIDs(documents)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return domain.Invalid("document_list cannot be empty.")
	}
	return s.change(ctx, a, false, func(q *sqlc.Queries) error {
		row, err := dataset(ctx, q, a)
		if err != nil {
			return err
		}
		if technique := value(row.IndexingTechnique); technique != "high_quality" {
			return domain.Invalid("Summary generation is only available for 'high_quality' indexing technique. Current indexing technique: " + technique)
		}
		if jsonObject(row.SummaryIndexSetting)["enable"] != true {
			return domain.Invalid("Summary index is not enabled for this dataset. Please enable it in the dataset settings.")
		}
		docs, err := q.LockDocuments(ctx, sqlc.LockDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: ids})
		if err != nil {
			return err
		}
		if len(docs) != len(documents) {
			return domain.ErrDocument
		}
		for _, doc := range docs {
			if doc.DocForm == "qa_model" {
				continue
			}
			if err = q.EnableDocumentSummary(ctx, sqlc.EnableDocumentSummaryParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: doc.ID}); err != nil {
				return err
			}
			if err = queue(ctx, q, a, doc.ID, "summary", nil); err != nil {
				return err
			}
		}
		return nil
	})
}
func (s *Store) SummaryStatus(ctx context.Context, a domain.Scope, id string) (object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrDocument
	}
	rows, err := sqlc.New(s.Pool).DocumentSummaryStatus(ctx, sqlc.DocumentSummaryStatusParams{Tenant: a.Tenant, Dataset: a.Dataset, Document: id})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, domain.ErrDocument
	}
	counts := map[string]int{"completed": 0, "generating": 0, "error": 0, "not_started": 0, "timeout": 0}
	summaries := []object{}
	for _, r := range rows {
		if r.Segment == "" {
			continue
		}
		if _, ok := counts[r.Status]; ok {
			counts[r.Status]++
		}
		var preview any
		if r.HasPreview {
			preview = r.Preview
		}
		summaries = append(summaries, object{"segment_id": r.Segment, "segment_position": r.Position, "status": r.Status, "summary_preview": preview,
			"error": r.Error, "created_at": timestamp(r.CreatedAt), "updated_at": timestamp(r.UpdatedAt)})
	}
	return object{"total_segments": len(summaries), "summary_status": counts, "summaries": summaries}, nil
}

func (s *Store) AutoDisabled(ctx context.Context, a domain.Scope) ([]string, error) {
	ids, err := sqlc.New(s.Pool).AutoDisabledDocuments(ctx, sqlc.AutoDisabledDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset})
	return list(ids), err
}
