package usecase

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Bound a run even if workspaces are claiming clusters as they become ready.
func (s *Service) RefillTiDB(ctx context.Context, target int) error {
	if target < 1 || s.TiDBCloud == nil {
		return domain.ErrVectorRoute
	}
	for left := target; left > 0; left -= domain.TiDBBatchSize {
		batch, err := s.Store.ReserveIdleTiDB(ctx, target)
		if err != nil || len(batch) == 0 {
			return err
		}
		created, createErr := s.TiDBCloud.CreateBatch(ctx, batch)
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = s.Store.RecordIdleTiDB(save, batch, created)
		cancel()
		if err != nil {
			return err
		}
		if createErr != nil {
			return createErr
		}
		if len(created) != len(batch) {
			return domain.ErrVectorRoute
		}
	}
	return nil
}

func (s *Service) RefreshTiDB(ctx context.Context) error {
	var cursor string
	for {
		batch, err := s.Store.PendingIdleTiDB(ctx, cursor)
		if err != nil || len(batch) == 0 {
			return err
		}
		if s.TiDBStatus == nil {
			return domain.ErrVectorRoute
		}
		ready, err := s.TiDBStatus(ctx, batch)
		if err != nil {
			return err
		}
		if err = s.Store.MarkIdleTiDB(ctx, ready); err != nil {
			return err
		}
		cursor = batch[len(batch)-1].ID
	}
}
