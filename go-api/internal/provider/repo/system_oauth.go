package repo

import (
	"context"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// SetSystemOAuthClient is for platform operators only. Unlike a workspace
// change, rotating one tool client invalidates its grants across tenants.
func (s *Store) SetSystemOAuthClient(ctx context.Context, key domain.OAuthProvider, params map[string]any) (string, error) {
	if key.Check("") != nil {
		return "", domain.ErrInvalid
	}
	sealed, err := crypto.EncryptSystemParams(s.Secret, params)
	if err != nil {
		return "", err
	}
	var id string
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if key.Trigger {
			if err := q.RemoveSystemTriggerClient(ctx, sqlc.RemoveSystemTriggerClientParams{PluginID: key.Plugin, Provider: key.Name}); err != nil {
				return err
			}
			var err error
			id, err = q.InsertSystemTriggerClient(ctx, sqlc.InsertSystemTriggerClientParams{PluginID: key.Plugin, Provider: key.Name, Sealed: sealed})
			return err
		}
		// Preserve the tool configuration ID even when replacing credentials.
		inserted, err := q.InsertSystemToolClient(ctx, sqlc.InsertSystemToolClientParams{PluginID: key.Plugin, Provider: key.Name, Sealed: sealed})
		if err == nil {
			id = inserted
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		row, err := q.LockGuestPlatformClient(ctx, sqlc.LockGuestPlatformClientParams{Plugin: key.Plugin, Provider: key.Name})
		if err != nil {
			return err
		}
		id = row.ID
		old, err := crypto.DecryptSystemParams(s.Secret, row.EncryptedOauthParams)
		if err != nil {
			return err
		}
		if reflect.DeepEqual(old, params) {
			return nil
		}
		if err = q.ChangeSystemToolClient(ctx, sqlc.ChangeSystemToolClientParams{ID: id, Sealed: sealed}); err != nil {
			return err
		}
		return disconnectClient(ctx, q, sqlc.DisconnectOAuthClientParams{Platform: true, Provider: key.String(), ClientID: id})
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
