package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Recheck the selected mode and bound identity under the same locks as
// the write. An Agent publish must not race a decision to enable access.
func (s *Store) WriteSettings(ctx context.Context, sc domain.Scope, change domain.SettingsChange) (domain.OpenSettings, error) {
	var out domain.OpenSettings
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, a sqlc.LockAppRow) error {
		if a.Mode != change.Mode || a.Status != "normal" {
			return domain.ErrMissing
		}
		if a.Mode == "agent" {
			id, err := q.LockOpenAgent(ctx, sqlc.LockOpenAgentParams{Tenant: sc.Tenant, App: sc.App})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if id != change.AgentID {
				return domain.ErrMissing
			}
		}
		current, err := readSettings(ctx, q, sc, a.Mode)
		if err != nil {
			return err
		}
		if enabled := change.APIEnabled; enabled != nil {
			if *enabled && !current.Ready {
				return domain.ErrAgentNotPublished
			}
			if *enabled != current.APIEnabled {
				if err = q.UpdateApp(ctx, sqlc.UpdateAppParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account, EnableApi: enabled}); err != nil {
					return err
				}
				current.APIEnabled = *enabled
			}
		}
		out = current
		return nil
	})
	if err != nil {
		return domain.OpenSettings{}, err
	}
	return out, nil
}
