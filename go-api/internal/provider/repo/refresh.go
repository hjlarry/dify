package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SystemToolOAuth(ctx context.Context, id domain.ID) (domain.Credentials, error) {
	if err := id.Check(""); err != nil {
		return nil, err
	}
	raw, err := sqlc.New(s.Pool).ToolSystemOAuthClient(ctx, sqlc.ToolSystemOAuthClientParams{PluginID: id.Plugin, Provider: id.Name})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Credentials{}, nil
	}
	if err != nil {
		return nil, err
	}
	params, err := crypto.DecryptSystemParams(s.Secret, raw)
	if err != nil {
		return nil, domain.ErrCredentials
	}
	return params, nil
}

func (s *Store) key(key string) string {
	if s.Prefix == "" {
		return key
	}
	return s.Prefix + ":" + key
}

func (s *Store) invalidateTool(ctx context.Context, tenant string, id domain.ID, credential string) {
	if s.Cache == nil {
		return
	}
	for _, name := range id.ToolNames() {
		key := s.key("tool_credentials:tenant_id:" + tenant + ":provider:" + name + ":credential_id:" + credential)
		for _, suffix := range []string{"", ":snapshot"} {
			s.Cache.Del(ctx, key+suffix)
		}
	}
}

// Hold the same per-credential Redis lease as the Python worker during
// migration. Never hold a database transaction across an OAuth network call.
func (s *Store) RefreshTool(ctx context.Context, sc domain.Scope, id domain.ID, credential string, refresh domain.RefreshToolFunc) (domain.ToolCredential, error) {
	var empty domain.ToolCredential
	if s.Cache == nil || uuid.Validate(credential) != nil || uuid.Validate(sc.Tenant) != nil {
		return empty, domain.ErrCredentials
	}
	key := s.key("oauth:credential-refresh:tool:" + sc.Tenant + ":" + credential)

	load := func() (domain.ToolCredential, error) {
		rows, err := s.ToolCredentials(ctx, sc, id, credential)
		if err != nil {
			return empty, err
		}
		if len(rows) != 1 || rows[0].Kind != "oauth2" {
			return empty, domain.ErrCredentialMissing
		}
		return rows[0], nil
	}
	var lock *db.Lease
	until := time.NewTimer(30 * time.Second)
	defer until.Stop()
	for {
		var err error
		lock, err = db.TryLease(ctx, s.Cache, key, time.Minute)
		if err != nil {
			return empty, err
		}
		if lock != nil {
			break
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-until.C:
			return empty, context.DeadlineExceeded
		case <-time.After(100 * time.Millisecond):
		}
		if r, err := load(); err != nil || !r.NeedsRefresh() {
			return r, err
		}
	}
	defer lock.Release()
	lease := lock.Context
	current, err := load()
	if err != nil || !current.NeedsRefresh() {
		return current, err
	}
	if !lock.Renew() {
		return empty, domain.ErrCredentialChanged
	}
	sealed, expires, err := refresh(lease, current)
	if err != nil {
		return empty, err
	}
	if !lock.Renew() {
		return empty, domain.ErrCredentialChanged
	}
	n, err := sqlc.New(s.Pool).RefreshToolCredential(lease, sqlc.RefreshToolCredentialParams{
		Tenant: sc.Tenant, Actor: sc.Account, ID: credential, OwnerID: current.Owner, Provider: current.Provider,
		Previous: current.Sealed, PreviousExpiration: current.ExpiresAt, Sealed: sealed, ExpiresAt: expires,
	})
	if err != nil {
		return empty, err
	}
	if n == 1 {
		s.invalidateTool(ctx, sc.Tenant, id, credential)
	}
	// Use only committed state. A simultaneous edit may have replaced or
	// revoked the credential while the provider was processing the refresh.
	latest, err := load()
	if err != nil {
		return empty, err
	}
	if n != 1 && latest.NeedsRefresh() {
		return empty, domain.ErrCredentialChanged
	}
	return latest, nil
}
