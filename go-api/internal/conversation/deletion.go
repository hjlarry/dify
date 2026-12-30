package conversation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func (s *Service) DeleteNext(ctx context.Context, uploads repo.FormUploads, objects blob.Store) (bool, error) {
	job, err := s.Store.ClaimDeletion(ctx)
	if err != nil || job == nil {
		return false, err
	}
	attempt, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	keys, err := s.Store.DetachDeletion(attempt, *job, uploads)
	if err == nil {
		for _, key := range keys {
			if !job.OwnsObject(key) {
				err = blob.ErrKey
				break
			}
			if err = objects.Remove(attempt, key); err != nil {
				break
			}
		}
	}
	return true, errors.Join(err, s.Store.FinishDeletion(ctx, *job, err == nil))
}

func (s *Service) RunDeletions(ctx context.Context, uploads repo.FormUploads, objects blob.Store, logger *slog.Logger) error {
	for ctx.Err() == nil {
		found, err := s.DeleteNext(ctx, uploads, objects)
		if err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "conversation cleanup remains pending")
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}
