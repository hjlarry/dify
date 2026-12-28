package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) Summarize(ctx context.Context, j domain.Job) error {
	if j.Kind != "summary" {
		return domain.ErrLease
	}
	a, err := s.importActor(ctx, j)
	if err != nil {
		return err
	}
	w, err := s.Store.BeginSummary(ctx, j, a)
	if err != nil || len(w.Segments) == 0 {
		return err
	}
	d := w.Source
	content, err := s.summarize(ctx, a, w.Segments[0].Content, d.Language, d.Summary, w.Segments[0].Files...)
	if err != nil {
		return err
	}
	if content == "" {
		return provider.ErrProtocol
	}
	m, err := s.model(ctx, a, "text-embedding", w.Index.ModelProvider, w.Index.Model)
	if err != nil {
		return err
	}
	chunks := []domain.IndexChunk{{SegmentInput: domain.SegmentInput{Content: &content}}}
	if err = s.countChunks(ctx, m, chunks); err != nil {
		return err
	}
	return s.Store.StageSummary(ctx, j, a, w, content, chunks[0].Tokens)
}
