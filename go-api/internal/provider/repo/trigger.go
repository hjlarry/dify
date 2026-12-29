package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) TriggerSubscriptions(ctx context.Context, sc domain.Scope, provider domain.ID, subscription string) ([]domain.TriggerSubscription, error) {
	if uuid.Validate(sc.Tenant) != nil || uuid.Validate(sc.Account) != nil || subscription != "" && uuid.Validate(subscription) != nil {
		return nil, domain.ErrInvalid
	}
	key := ""
	if provider != (domain.ID{}) || subscription == "" {
		if err := provider.Check(""); err != nil {
			return nil, err
		}
		key = provider.String()
	}
	rows, err := sqlc.New(s.Pool).VisibleTriggerSubscriptions(ctx, sqlc.VisibleTriggerSubscriptionsParams{Tenant: sc.Tenant, Actor: sc.Account, Provider: key, Subscription: subscription})
	if err != nil {
		return nil, err
	}
	out := make([]domain.TriggerSubscription, 0, len(rows))
	for _, row := range rows {
		var params domain.Object
		if json.Unmarshal([]byte(row.Parameters), &params) != nil || params == nil {
			return nil, domain.ErrInvalid
		}
		out = append(out, domain.TriggerSubscription{ID: row.ID, Provider: row.ProviderID, Tenant: row.Tenant, Name: row.Name, Owner: row.OwnerID,
			Endpoint: row.EndpointID, Kind: row.CredentialType, Visibility: row.Visibility, Parameters: params, Credentials: row.Credentials, Properties: row.Properties,
			Expires: row.ExpiresAt, CredentialExpires: row.CredentialExpiresAt, Workflows: row.Workflows})
	}
	return out, nil
}

func (s *Store) triggerDraftKey(id string) string { return s.key("trigger:subscription:builder:" + id) }

func (s *Store) TriggerDraft(ctx context.Context, sc domain.Scope, provider domain.ID, id string) (*domain.TriggerDraft, error) {
	if uuid.Validate(sc.Tenant) != nil || uuid.Validate(sc.Account) != nil || provider.Check("") != nil || uuid.Validate(id) != nil {
		return nil, domain.ErrInvalid
	}
	data, err := s.Cache.Get(ctx, s.triggerDraftKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var draft domain.TriggerDraft
	if json.Unmarshal(data, &draft) != nil || !draft.Owned(sc, provider, id) || draft.Credentials == nil || draft.Properties == nil || draft.Parameters == nil {
		return nil, domain.ErrMissing
	}
	return &draft, nil
}
