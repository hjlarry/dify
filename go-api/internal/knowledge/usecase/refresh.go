package usecase

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

func (s *Service) Refresh(ctx context.Context, j domain.Job) error {
	if j.Kind != "refresh" && j.Kind != "purge" {
		return domain.ErrLease
	}
	start := time.Now()
	w, err := s.Store.IndexWork(ctx, j)
	if err != nil {
		return err
	}
	if j.Kind == "purge" && j.Details["auto_disable"] == true && w.Source.Enabled {
		// An explicit enable committed before this delivery.
		return s.Store.Finish(ctx, j, nil)
	}
	var a domain.Scope
	if w.Current {
		a, err = s.importActor(ctx, j)
		if err != nil {
			return err
		}
	}
	change := domain.IndexUpdate{Drop: j.IDs("nodes")}
	if w.Current && w.Index.Technique == "economy" {
		change.Terms = make(map[string][]string, len(w.Segments))
		for _, v := range w.Segments {
			if err = ctx.Err(); err != nil {
				return err
			}
			if v.Node == "" {
				return domain.ErrIndexChanged
			}
			if !w.Publish(v) {
				change.Drop = append(change.Drop, v.Node)
				continue
			}
			terms := v.Keywords
			if len(terms) == 0 {
				terms, err = keyword.Extract(v.Content, w.Index.KeywordNumber)
				if err != nil {
					return err
				}
			}
			change.Terms[v.Node] = terms
		}
	}
	if w.Current && w.Index.Technique == "high_quality" || domain.Text(j.Details["backend"]) != "" {
		if err = s.writeVectors(ctx, j, a, w); err != nil {
			return err
		}
	}
	change.RefreshUsage = j.Kind == "purge" && j.Details["auto_disable"] != true && j.Details["settings"] != true && s.Auth != nil && s.Auth.Config.Edition == "CLOUD"
	change.Elapsed = time.Since(start).Seconds()
	return s.Store.CommitIndex(ctx, j, a, w, change)
}
