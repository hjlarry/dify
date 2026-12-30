package usecase

import (
	"context"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

// SweepGuestConnections keeps one fixed UTC cutoff across all pages. A
// failed row is retried on the next sweep without blocking subsequent pages.
func (s *Service) SweepGuestConnections(ctx context.Context, before time.Time, batch int, logger *slog.Logger) error {
	var cursor connection.Inactive
	for {
		page, err := s.Apps.InactiveGuests(ctx, before, cursor, batch)
		if err != nil || len(page) == 0 {
			return err
		}
		for _, candidate := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			deleted, err := s.Apps.ExpireGuest(ctx, candidate, before)
			if err != nil {
				logger.ErrorContext(ctx, "guest connection expiry failed", "connection_id", candidate.ID)
				continue
			}
			if deleted.Info.ID == "" {
				continue
			}
			logger.InfoContext(ctx, "guest connection expired", "connection_id", deleted.Info.ID, "credential_type", deleted.Info.Kind)
			if deleted.Info.Kind == "oauth2" {
				s.revokeDeleted(ctx, candidate.Guest, deleted)
			}
		}
		cursor = page[len(page)-1]
	}
}
