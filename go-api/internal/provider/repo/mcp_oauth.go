package repo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SaveMCPAuthorization(ctx context.Context, tenant string, row domain.MCPTool) (int64, error) {
	rev, err := sqlc.New(s.Pool).SaveMCPAuthorization(ctx, sqlc.SaveMCPAuthorizationParams{
		Tenant: tenant, Tool: row.ID, Revision: row.Revision, Credentials: row.Credentials, Authed: row.Authed, Tools: row.Tools,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrCredentialChanged
	}
	return rev, err
}

func mcpStateKey(nonce string) bool {
	if len(nonce) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	return err == nil && len(raw) == 32
}

func (s *Store) SaveMCPAttempt(ctx context.Context, nonce string, state domain.MCPAttempt) error {
	if s.Cache == nil || !mcpStateKey(nonce) || state.Revision <= 0 || uuid.Validate(state.Actor) != nil || state.LegacyClient != nil || state.Server != "" {
		return domain.ErrOAuthContext
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	ok, err := s.Cache.SetNX(ctx, s.key("oauth_state:"+nonce), data, domain.OAuthTTL).Result()
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrOAuthContext
	}
	return nil
}

func (s *Store) TakeMCPAttempt(ctx context.Context, nonce string) (domain.MCPAttempt, error) {
	var state domain.MCPAttempt
	if s.Cache == nil || !mcpStateKey(nonce) {
		return state, domain.ErrOAuthContext
	}
	data, err := s.Cache.GetDel(ctx, s.key("oauth_state:"+nonce)).Bytes()
	if errors.Is(err, redis.Nil) {
		return state, domain.ErrOAuthContext
	}
	if err != nil {
		return state, err
	}
	if json.Unmarshal(data, &state) != nil || uuid.Validate(state.Tenant) != nil || uuid.Validate(state.Provider) != nil ||
		state.Metadata.Token == "" || state.Verifier == "" || state.Redirect == "" {
		return domain.MCPAttempt{}, domain.ErrOAuthContext
	}
	legacy := state.Actor == "" && state.Revision == 0 && state.Server != "" && state.LegacyClient != nil && state.LegacyClient.ID != ""
	if !legacy && (uuid.Validate(state.Actor) != nil || state.Revision <= 0) {
		return domain.MCPAttempt{}, domain.ErrOAuthContext
	}
	return state, nil
}

// Serialise refreshes across API and worker processes. Some issuers
// invalidate the previous refresh token as soon as the next one is issued.
func (s *Store) WithMCPRefresh(ctx context.Context, tenant, id string, fn func(context.Context) error) error {
	if s.Cache == nil || uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return domain.ErrCredentials
	}
	leaseCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		lock, err := db.TryLease(leaseCtx, s.Cache, s.key("mcp:refresh:"+tenant+":"+id), time.Minute)
		if err != nil {
			return err
		}
		if lock != nil {
			defer lock.Release()
			return fn(lock.Context)
		}
		select {
		case <-leaseCtx.Done():
			return leaseCtx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
