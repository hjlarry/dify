package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Store) SaveSourceAuthorization(ctx context.Context, state domain.SourceAuthorization) (string, error) {
	if s.Cache == nil {
		return "", domain.ErrSourceOAuth
	}
	state.Flow = "datasource"
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	id := uuid.NewString()
	if err = s.Cache.Set(ctx, s.cacheKey("oauth_proxy_context:"+id), data, domain.SourceAuthorizationTTL).Err(); err != nil {
		return "", err
	}
	return id, nil
}
func (s *Store) TakeSourceAuthorization(ctx context.Context, id string) (domain.SourceAuthorization, error) {
	var state domain.SourceAuthorization
	if s.Cache == nil || uuid.Validate(id) != nil {
		return state, domain.ErrForbidden
	}
	raw, err := s.Cache.GetDel(ctx, s.cacheKey("oauth_proxy_context:"+id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return state, domain.ErrForbidden
	}
	if err != nil {
		return state, err
	}
	if json.Unmarshal(raw, &state) != nil || uuid.Validate(state.Tenant) != nil || uuid.Validate(state.Actor) != nil || state.Identifier == "" || state.Builder != "" || state.Flow != "" && state.Flow != "datasource" || state.Credential != "" && uuid.Validate(state.Credential) != nil {
		return domain.SourceAuthorization{}, domain.ErrForbidden
	}
	return state, nil
}
