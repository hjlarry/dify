package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Store) SaveOAuthAttempt(ctx context.Context, state domain.OAuthAttempt) (string, error) {
	if s.Cache == nil {
		return "", domain.ErrOAuthContext
	}
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	id := uuid.NewString()
	return id, s.Cache.Set(ctx, s.key("oauth_proxy_context:"+id), data, domain.OAuthTTL).Err()
}

func (s *Store) TakeOAuthAttempt(ctx context.Context, id string) (domain.OAuthAttempt, error) {
	var state domain.OAuthAttempt
	if s.Cache == nil || uuid.Validate(id) != nil {
		return state, domain.ErrOAuthContext
	}
	data, err := s.Cache.GetDel(ctx, s.key("oauth_proxy_context:"+id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return state, domain.ErrOAuthContext
	}
	if err != nil {
		return state, err
	}
	// Web OAuth uses the same Redis namespace with a distinct purpose.
	var proxy struct {
		domain.OAuthAttempt
		Purpose string `json:"purpose"`
	}
	if json.Unmarshal(data, &proxy) != nil || proxy.Purpose != "" {
		return state, domain.ErrOAuthContext
	}
	state = proxy.OAuthAttempt
	if uuid.Validate(state.Tenant) != nil || uuid.Validate(state.Actor) != nil ||
		state.Credential != "" || state.Draft != "" && uuid.Validate(state.Draft) != nil {
		return domain.OAuthAttempt{}, domain.ErrOAuthContext
	}
	return state, nil
}
