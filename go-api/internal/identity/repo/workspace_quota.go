package repo

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

// Use the same key and renewal interval as the legacy quota guard so a
// rolling upgrade cannot admit two workspaces for the last licensed slot.
func (s *Sessions) WithWorkspaceQuota(ctx context.Context, create func(context.Context, func(context.Context) error) error) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for {
		lease, err := db.TryLease(ctx, s.client, s.prefix+"workspace:creation:quota", time.Minute)
		if err != nil {
			return err
		}
		if lease != nil {
			defer lease.Release()
			return create(lease.Context, func(context.Context) error {
				if !lease.Renew() {
					return domain.ErrUnavailable
				}
				return nil
			})
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
