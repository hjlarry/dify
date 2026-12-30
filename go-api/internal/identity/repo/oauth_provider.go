package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The release has a non-unique client index. An ambiguous client must not
// select either application's redirect list or credentials.
func (s *Store) ProviderApplication(ctx context.Context, client string) (domain.ProviderApplication, error) {
	var app domain.ProviderApplication
	rows, err := sqlc.New(s.pool).ProviderApplications(ctx, client)
	if err != nil {
		return app, err
	}
	if len(rows) == 0 {
		return app, domain.ErrProviderClient
	}
	if len(rows) != 1 {
		return app, domain.ErrUnavailable
	}
	row := rows[0]
	if json.Unmarshal(row.AppLabel, &app.Label) != nil || app.Label == nil || json.Unmarshal(row.RedirectUris, &app.Redirects) != nil || app.Redirects == nil {
		return domain.ProviderApplication{}, domain.ErrUnavailable
	}
	app.ClientID, app.Secret, app.Icon, app.Scope, app.Auto = row.ClientID, row.ClientSecret, row.AppIcon, row.Scope, row.AutoAuthorize
	return app, nil
}

func (s *Store) ProviderAccount(ctx context.Context, id string) (domain.ProviderAccount, error) {
	row, err := sqlc.New(s.pool).OAuthProviderAccount(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ProviderAccount{}, domain.ErrProviderAccess
	}
	if err != nil {
		return domain.ProviderAccount{}, err
	}
	return domain.ProviderAccount{ID: row.ID, Name: row.Name, Email: row.Email, Avatar: row.Avatar, Language: row.InterfaceLanguage, Zone: row.Timezone, CreatedAt: row.CreatedAt.Time.Unix(), Status: row.Status}, nil
}

// Console provider grants are separate from first-party sessions and the
// durable OpenAPI grant families. Preserve the 1.21.1 Redis keys and TTLs.
func (s *Sessions) providerKey(client, kind, value string) string {
	return s.prefix + "oauth_provider:" + client + ":" + kind + ":" + value
}

func (s *Sessions) IssueProviderCode(ctx context.Context, client, account string) (string, error) {
	code := uuid.NewString()
	if err := s.client.Set(ctx, s.providerKey(client, "authorization_code", code), account, domain.ProviderCodeTTL).Err(); err != nil {
		return "", err
	}
	return code, nil
}

func (s *Sessions) ExchangeProviderCode(ctx context.Context, client, code string) (domain.ProviderTokens, error) {
	account, err := s.client.GetDel(ctx, s.providerKey(client, "authorization_code", code)).Result()
	if errors.Is(err, redis.Nil) || err == nil && account == "" {
		return domain.ProviderTokens{}, domain.ErrProviderCode
	}
	if err != nil {
		return domain.ProviderTokens{}, err
	}
	return s.providerTokens(ctx, client, account, "")
}

func (s *Sessions) RefreshProviderAccess(ctx context.Context, client, refresh string) (domain.ProviderTokens, error) {
	account, err := s.client.Get(ctx, s.providerKey(client, "refresh_token", refresh)).Result()
	if errors.Is(err, redis.Nil) || err == nil && account == "" {
		return domain.ProviderTokens{}, domain.ErrProviderRefresh
	}
	if err != nil {
		return domain.ProviderTokens{}, err
	}
	return s.providerTokens(ctx, client, account, refresh)
}

func (s *Sessions) providerTokens(ctx context.Context, client, account, refresh string) (domain.ProviderTokens, error) {
	access := uuid.NewString()
	if err := s.client.Set(ctx, s.providerKey(client, "access_token", access), account, domain.ProviderAccessTTL).Err(); err != nil {
		return domain.ProviderTokens{}, err
	}
	if refresh == "" {
		refresh = uuid.NewString()
		if err := s.client.Set(ctx, s.providerKey(client, "refresh_token", refresh), account, domain.ProviderRefreshTTL).Err(); err != nil {
			return domain.ProviderTokens{}, err
		}
	}
	return domain.ProviderTokens{Access: access, Refresh: refresh, ExpiresIn: int(domain.ProviderAccessTTL.Seconds()), TokenType: "Bearer"}, nil
}

func (s *Sessions) ResolveProviderAccess(ctx context.Context, client, token string) (string, error) {
	id, err := s.client.Get(ctx, s.providerKey(client, "access_token", token)).Result()
	if errors.Is(err, redis.Nil) || err == nil && id == "" {
		return "", domain.ErrProviderAccess
	}
	return id, err
}
