package repo

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func childrenOf(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef) ([]sqlc.LockSegmentChildrenRow, error) {
	return q.LockSegmentChildren(ctx, sqlc.LockSegmentChildrenParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment})
}
func addChild(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, content, kind string, pos int32) (string, error) {
	id := uuid.NewString()
	err := q.AddSegmentChild(ctx, sqlc.AddSegmentChildParams{Child: id, Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, Position: pos,
		Content: content, Words: int32(utf8.RuneCountInString(content)), Node: uuid.NewString(), Hash: domain.TextHash(content), Kind: kind, Actor: r.Account})
	return id, err
}
func (s *Store) mutateChildren(ctx context.Context, q *sqlc.Queries, r domain.SegmentRef, c domain.SegmentChange) ([]object, error) {
	rows, err := childrenOf(ctx, q, r)
	if err != nil {
		return nil, err
	}
	existing := map[string]sqlc.LockSegmentChildrenRow{}
	var pos int32
	for _, child := range rows {
		existing[child.ID] = child
		pos = max(pos, child.Position)
	}
	if r.Child != "" {
		if _, ok := existing[r.Child]; !ok {
			return nil, domain.ErrChild
		}
	}
	changed := map[string]bool{}
	for _, input := range c.Children {
		if input.ID == "" {
			pos++
			id, err := addChild(ctx, q, r, input.Content, "customized", pos)
			if err != nil {
				return nil, err
			}
			changed[id] = true
			continue
		}
		row, ok := existing[input.ID]
		if !ok {
			return nil, domain.ErrChild
		}
		delete(existing, input.ID)
		if input.Content == row.Content && c.Kind == "child-replace" {
			continue
		}
		err = q.EditSegmentChild(ctx, sqlc.EditSegmentChildParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, Child: row.ID, Actor: r.Account,
			Content: input.Content, Words: int32(utf8.RuneCountInString(input.Content)), Hash: domain.TextHash(input.Content)})
		if err != nil {
			return nil, err
		}
		changed[row.ID] = true
	}
	var deleted, stale []string
	for id, row := range existing {
		if c.Kind == "child-replace" || c.Kind == "child-delete" && id == r.Child {
			deleted = append(deleted, id)
			if row.Node != "" {
				stale = append(stale, row.Node)
			}
		}
	}
	if len(deleted) > 0 {
		err = q.RemoveSegmentChildren(ctx, sqlc.RemoveSegmentChildrenParams{Tenant: r.Tenant, Dataset: r.Dataset, Document: r.Document, Segment: r.Segment, Ids: deleted})
		if err != nil {
			return nil, err
		}
	}
	if len(deleted)+len(changed) > 0 {
		k, e := s.index(ctx, q, r.Tenant, r.Dataset)
		if e != nil {
			return nil, e
		}
		if err = queue(ctx, q, r.Scope, r.Document, "refresh", object{"segments": []string{r.Segment}, "nodes": stale, "collection": k.Collection, "backend": k.Backend, "multimodal": k.Multimodal}); err != nil {
			return nil, err
		}
	}
	out := make([]object, 0, len(changed))
	if len(changed) == 0 {
		return out, nil
	}
	rows, err = childrenOf(ctx, q, r)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if changed[row.ID] {
			out = append(out, object{"id": row.ID, "segment_id": r.Segment, "content": row.Content, "position": row.Position, "word_count": row.WordCount, "type": row.Type, "created_at": timestamp(row.CreatedAt), "updated_at": timestamp(row.UpdatedAt)})
		}
	}
	return out, nil
}
