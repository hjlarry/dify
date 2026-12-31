package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ReadOAuthClient(ctx context.Context, sc domain.Scope, key domain.OAuthProvider) (domain.OAuthClientSnapshot, error) {
	if uuid.Validate(sc.Tenant) != nil || key.Check("") != nil {
		return domain.OAuthClientSnapshot{}, domain.ErrInvalid
	}
	q := sqlc.New(s.Pool)
	args := sqlc.ReadToolClientParams{Tenant: sc.Tenant, PluginID: key.Plugin, Provider: key.Name}
	var row sqlc.ReadToolClientRow
	var err error
	if key.Trigger {
		trigger, e := q.ReadTriggerClient(ctx, sqlc.ReadTriggerClientParams(args))
		row, err = sqlc.ReadToolClientRow(trigger), e
	} else {
		row, err = q.ReadToolClient(ctx, args)
	}
	return domain.OAuthClientSnapshot{ID: row.ClientID, Enabled: row.Enabled, Sealed: row.Sealed, System: row.SystemParams, SystemID: row.SystemID}, err
}

// SaveOAuthClient compares the encrypted snapshot after plugin and vault I/O.
// No network requests run while holding the workspace write lock.
func (s *Store) SaveOAuthClient(ctx context.Context, sc domain.Scope, key domain.OAuthProvider, previous domain.OAuthClientSnapshot, sealed string, enabled bool) error {
	if key.Check("") != nil || sealed == "" || previous.ID != "" && uuid.Validate(previous.ID) != nil {
		return domain.ErrInvalid
	}
	return s.write(ctx, sc, func(q *sqlc.Queries) error {
		var n int64
		var err error
		if previous.ID == "" {
			args := sqlc.SaveToolClientParams{ClientID: uuid.NewString(), Tenant: sc.Tenant, PluginID: key.Plugin, Provider: key.Name, Enabled: enabled, Sealed: sealed}
			if key.Trigger {
				n, err = q.SaveTriggerClient(ctx, sqlc.SaveTriggerClientParams(args))
			} else {
				n, err = q.SaveToolClient(ctx, args)
			}
		} else {
			args := sqlc.ChangeToolClientParams{ClientID: previous.ID, Tenant: sc.Tenant, PluginID: key.Plugin, Provider: key.Name, Enabled: enabled, Sealed: sealed, PreviousEnabled: previous.Enabled, PreviousSealed: previous.Sealed}
			if key.Trigger {
				n, err = q.ChangeTriggerClient(ctx, sqlc.ChangeTriggerClientParams(args))
			} else {
				n, err = q.ChangeToolClient(ctx, args)
			}
		}
		if err != nil {
			return err
		}
		if n == 0 {
			if key.Trigger {
				return domain.ErrTriggerClientChanged
			}
			return domain.ErrToolClientChanged
		}
		if !key.Trigger && previous.ID != "" && (previous.Sealed != sealed || previous.Enabled && !enabled) {
			return disconnectClient(ctx, q, sqlc.DisconnectOAuthClientParams{Tenant: sc.Tenant, Provider: key.String(), ClientID: previous.ID})
		}
		return nil
	})
}

func (s *Store) DeleteOAuthClient(ctx context.Context, sc domain.Scope, key domain.OAuthProvider) error {
	if key.Check("") != nil {
		return domain.ErrInvalid
	}
	return s.write(ctx, sc, func(q *sqlc.Queries) error {
		args := sqlc.RemoveToolClientParams{Tenant: sc.Tenant, PluginID: key.Plugin, Provider: key.Name}
		var id string
		var err error
		if key.Trigger {
			id, err = q.RemoveTriggerClient(ctx, sqlc.RemoveTriggerClientParams(args))
		} else {
			id, err = q.RemoveToolClient(ctx, args)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || key.Trigger {
			return err
		}
		return disconnectClient(ctx, q, sqlc.DisconnectOAuthClientParams{Tenant: sc.Tenant, Provider: key.String(), ClientID: id})
	})
}

func disconnectClient(ctx context.Context, q *sqlc.Queries, args sqlc.DisconnectOAuthClientParams) error {
	n, err := q.DisconnectOAuthClient(ctx, args)
	if err != nil || n == 0 {
		return err
	}
	if err = q.ClearAppClientChoices(ctx, sqlc.ClearAppClientChoicesParams(args)); err != nil {
		return err
	}
	return q.ClearSessionClientChoices(ctx, sqlc.ClearSessionClientChoicesParams(args))
}
