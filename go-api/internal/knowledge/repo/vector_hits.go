package repo

import (
	"context"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) VectorDocuments(ctx context.Context, k domain.Index, documents []string) ([]string, error) {
	if len(documents) == 0 {
		return documents, nil
	}
	ids, err := sqlc.New(s.Pool).VectorDocumentAttachments(ctx, sqlc.VectorDocumentAttachmentsParams{Tenant: k.Tenant, Dataset: k.Dataset, Documents: documents})
	return append(documents, ids...), err
}

func (s *Store) resolvePoints(ctx context.Context, q *sqlc.Queries, k domain.Index, docs []string, points []domain.Point) ([]domain.PointMatch, error) {
	current, err := s.index(ctx, q, k.Tenant, k.Dataset)
	if err != nil {
		return nil, err
	}
	if !k.SameStore(current) {
		return nil, domain.ErrIndexChanged
	}
	var nodes, files []string
	byNode := make(map[string][]domain.Point, len(points))
	for _, p := range points {
		if p.Dataset != k.Dataset || p.Node == "" || math.IsNaN(p.Score) || math.IsInf(p.Score, 0) {
			continue
		}
		if p.Type == "image" {
			if uuid.Validate(p.Node) != nil || p.Summary {
				continue
			}
			files = append(files, p.Node)
		} else {
			if p.Document == "" || p.Type != "" && p.Type != "text" {
				continue
			}
			nodes = append(nodes, p.Node)
		}
		byNode[p.Node] = append(byNode[p.Node], p)
	}
	if len(byNode) == 0 {
		return nil, nil
	}
	rows, err := q.VectorOwners(ctx, sqlc.VectorOwnersParams{Tenant: k.Tenant, Dataset: k.Dataset, Documents: list(docs), Filtered: docs != nil, Nodes: list(nodes), Images: list(files)})
	if err != nil {
		return nil, err
	}
	valid := map[string][]domain.PointMatch{}
	for _, r := range rows {
		if r.Content == "" {
			continue
		}
		var best domain.Point
		for _, p := range byNode[r.Node] {
			if (r.Kind == "image") != (p.Type == "image") || (r.Kind == "summary") != p.Summary {
				continue
			}
			if p.Type != "image" && p.Document != r.Document || p.Summary && p.Original != r.Segment {
				continue
			}
			if p.Hash != "" && r.Hash != "" && p.Hash != r.Hash {
				continue
			}
			if best.Node == "" || p.Score > best.Score {
				best = p
			}
		}
		if best.Node == "" {
			continue
		}
		// Discard provider-supplied text. Only the current tenant-owned rows
		// are passed to an external reranker or returned to a caller.
		best.Content, best.Vector, best.Hash = r.Content, nil, r.Hash
		valid[r.Node] = append(valid[r.Node], domain.PointMatch{Point: best, Segment: r.Segment, Owner: r.Document, ID: r.ID, Kind: r.Kind, Position: int(r.Position)})
	}
	var result []domain.PointMatch
	for _, p := range points {
		if p.Dataset != k.Dataset {
			continue
		}
		result = append(result, valid[p.Node]...)
		delete(valid, p.Node)
	}
	return result, nil
}

func (s *Store) VerifiedPoints(ctx context.Context, k domain.Index, points []domain.Point, filter *domain.Filter) ([]domain.Point, error) {
	if len(points) == 0 {
		return nil, nil
	}
	var out []domain.Point
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		docs, err := matchDocuments(ctx, q, k, filter)
		if err != nil {
			return err
		}
		rows, err := s.resolvePoints(ctx, q, k, docs, points)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if len(out) == 0 || out[len(out)-1].Node != r.Node {
				out = append(out, r.Point)
			}
		}
		return nil
	})
	return out, err
}
