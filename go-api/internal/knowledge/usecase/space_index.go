package usecase

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// A single deadline spans backend discovery, all authorized windows and
// connection cleanup. No successfully completed prefix escapes a later error.
func (s *Service) SpaceIndex(ctx context.Context, r domain.SpaceRequest, deadline int64) (out domain.SpaceIndexResult, err error) {
	var empty domain.SpaceIndexResult
	if s.OpenIndex == nil {
		return empty, domain.ErrVectorRoute
	}
	if r.Operation == "search" {
		until := time.Now().Add(50 * time.Second)
		if t := time.UnixMilli(deadline); deadline > 0 && t.Before(until) {
			until = t
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, until)
		defer cancel()
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
	}
	write := r.Operation == "upsert"
	if write && !r.Scope.Text() && s.SpaceBackend == "tidb_on_qdrant" && s.Auth.Config.Edition == "CLOUD" {
		if err := s.reserveBatch(ctx, r.Scope.Tenant, "knowledgefs:"+r.BatchID(), len(r.Points), func() (int, error) { return r.Scope.Dimension, nil }); err != nil {
			return empty, err
		}
	}
	client, err := s.OpenIndex(ctx, r.Scope, write)
	if err != nil {
		return empty, err
	}
	defer func() {
		closeErr := client.Close()
		if err == nil {
			if err = ctx.Err(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			out = empty
		}
	}()
	names := r.Scope.Collections(write)
	if len(r.IDs) <= domain.SpaceWindow {
		return executeSpaceWindow(ctx, client, r, names)
	}
	out = domain.SpaceIndexResult{Points: []domain.SpacePoint{}, Matches: []domain.SpaceMatch{}}
	for ids := range slices.Chunk(r.IDs, domain.SpaceWindow) {
		r.IDs = ids
		batch, err := executeSpaceWindow(ctx, client, r, names)
		if err != nil {
			return empty, err
		}
		out.Batches = append(out.Batches, batch.Matches)
	}
	return out, nil
}

func executeSpaceWindow(ctx context.Context, client domain.SpaceIndexClient, r domain.SpaceRequest, names []string) (domain.SpaceIndexResult, error) {
	var empty domain.SpaceIndexResult
	result := domain.SpaceIndexResult{Points: []domain.SpacePoint{}, Matches: []domain.SpaceMatch{}}
	authorized := make(map[string]bool, len(r.IDs))
	for _, id := range r.IDs {
		authorized[id] = true
	}
	read := map[string]bool{}
	scores := map[string]float64{}
	found := false
	for _, name := range names {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		row, err := client.Execute(ctx, name, r)
		if err != nil {
			return empty, err
		}
		if row == nil {
			continue
		}
		found = true
		if len(row.Batches) != 0 || len(row.Points) > 0 && r.Operation != "get" || len(row.Matches) > 0 && r.Operation != "search" || len(row.Matches) > r.Limit {
			return empty, domain.ErrVectorStore
		}
		seen := map[string]bool{}
		for _, p := range row.Points {
			if !authorized[p.ID] || seen[p.ID] || !p.Valid(r.Scope) {
				return empty, domain.ErrVectorStore
			}
			seen[p.ID] = true
			if !read[p.ID] {
				read[p.ID] = true
				result.Points = append(result.Points, p)
			}
		}
		for i, m := range row.Matches {
			if !authorized[m.ID] || seen[m.ID] {
				return empty, domain.ErrVectorStore
			}
			seen[m.ID] = true
			if m.Score == nil {
				if !r.Scope.Raw() {
					return empty, domain.ErrVectorStore
				}
			} else if math.IsInf(*m.Score, 0) || math.IsNaN(*m.Score) {
				return empty, domain.ErrVectorStore
			}
			if r.Scope.Text() {
				// Native text filters may be unscored. A batch must use one format.
				if i != 0 && (m.Score == nil) != (row.Matches[0].Score == nil) {
					return empty, domain.ErrVectorStore
				}
				result.Matches = append(result.Matches, m)
			} else if prev, ok := scores[m.ID]; !ok || *m.Score > prev {
				scores[m.ID] = *m.Score
			}
		}
	}
	if !found && (r.Operation == "search" || r.Operation == "upsert") {
		return empty, domain.ErrVectorStore
	}
	if len(scores) > 0 {
		for id, score := range scores {
			result.Matches = append(result.Matches, domain.SpaceMatch{ID: id, Score: &score})
		}
		slices.SortFunc(result.Matches, func(a, b domain.SpaceMatch) int {
			if diff := cmp.Compare(*b.Score, *a.Score); diff != 0 {
				return diff
			}
			return cmp.Compare(a.ID, b.ID)
		})
		result.Matches = result.Matches[:min(r.Limit, len(result.Matches))]
	}
	return result, nil
}
