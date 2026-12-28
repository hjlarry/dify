package repo

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func segmentParent(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef) (domain.SegmentParent, error) {
	if err := r.Validate(); err != nil {
		return domain.SegmentParent{}, err
	}
	p, err := q.SegmentParent(ctx, sqlc.SegmentParentParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document})
	if err != nil {
		return domain.SegmentParent{}, missing(err, domain.ErrDocument)
	}
	return domain.SegmentParent{RuleID: p.RuleID, Form: p.DocForm, Status: p.IndexingStatus, Enabled: p.Enabled, Archived: p.Archived, Model: p.Model, Provider: p.Provider, Technique: p.Technique}, nil
}
func (s *Store) SegmentParent(ctx context.Context, r domain.SegmentRef) (domain.SegmentParent, error) {
	return segmentParent(ctx, sqlc.New(s.Pool), r)
}

func segmentView(r sqlc.SegmentViewsRow) (object, error) {
	var children, attachments []object
	if err := json.Unmarshal(r.Children, &children); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(r.Attachments, &attachments); err != nil {
		return nil, err
	}
	var keywords []string
	if len(r.Keywords) > 0 {
		if err := json.Unmarshal(r.Keywords, &keywords); err != nil {
			keywords = nil
		}
	}
	return object{
		"id": r.ID, "document_id": r.Document, "content": r.Content, "answer": r.Answer, "word_count": r.WordCount, "tokens": r.Tokens, "keywords": keywords,
		"position": r.Position, "index_node_id": r.IndexNodeID, "index_node_hash": r.IndexNodeHash, "hit_count": r.HitCount, "enabled": r.Enabled,
		"disabled_at": timestamp(r.DisabledAt), "disabled_by": nullable(r.DisabledBy), "status": r.Status,
		"created_by": r.Actor, "created_at": timestamp(r.CreatedAt), "updated_at": timestamp(r.UpdatedAt), "updated_by": nullable(r.UpdatedBy),
		"indexing_at": timestamp(r.IndexingAt), "completed_at": timestamp(r.CompletedAt), "error": r.Error, "stopped_at": timestamp(r.StoppedAt),
		"child_chunks": children, "attachments": attachments, "summary": r.Summary,
	}, nil
}
func segmentViews(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, ids []string) ([]object, error) {
	if len(ids) == 0 {
		return []object{}, nil
	}
	rows, err := q.SegmentViews(ctx, sqlc.SegmentViewsParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Ids: ids})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, domain.ErrSegment
	}
	out := make([]object, len(rows))
	for i, v := range rows {
		if out[i], err = segmentView(v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) Segments(ctx context.Context, r domain.SegmentRef, f domain.SegmentFilter, children bool) (domain.SegmentPage, error) {
	var out domain.SegmentPage
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		parent, err := segmentParent(ctx, q, r)
		if err != nil {
			return err
		}
		out.Form = parent.Form
		var total int64
		var data []object
		if children {
			if _, err = q.SegmentOwner(ctx, sqlc.SegmentOwnerParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment}); err != nil {
				return missing(err, domain.ErrSegment)
			}
			page, err := q.ChildChunkPage(ctx, sqlc.ChildChunkPageParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, Keyword: f.Keyword, StartAt: f.Offset(), PageSize: int32(f.Limit)})
			if err != nil {
				return err
			}
			if err = json.Unmarshal(page.Results, &data); err != nil {
				return err
			}
			total = page.Total
		} else {
			ids := []string{r.Segment}
			total = 1
			if r.Segment == "" {
				page, err := q.SegmentPage(ctx, sqlc.SegmentPageParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Keyword: f.Keyword,
					Statuses: list(f.Statuses), Hits: f.Hits, Enabled: f.Enabled, StartAt: f.Offset(), PageSize: int32(f.Limit)})
				if err != nil {
					return err
				}
				ids, total = page.Results, page.Total
			}
			data, err = segmentViews(ctx, q, r, ids)
			if err != nil {
				return err
			}
		}
		out.Page = f.Result(total, data)
		return nil
	})
	return out, err
}
