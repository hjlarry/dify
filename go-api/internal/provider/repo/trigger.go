package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) TriggerSubscriptions(ctx context.Context, sc domain.Scope, provider domain.ID, subscription string) ([]domain.TriggerSubscription, error) {
	return visibleSubscriptions(ctx, sqlc.New(s.Pool), sc, provider, subscription)
}

func visibleSubscriptions(ctx context.Context, q *sqlc.Queries, sc domain.Scope, provider domain.ID, subscription string) ([]domain.TriggerSubscription, error) {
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
	rows, err := q.VisibleTriggerSubscriptions(ctx, sqlc.VisibleTriggerSubscriptionsParams{Tenant: sc.Tenant, Actor: sc.Account, Provider: key, Subscription: subscription})
	if err != nil {
		return nil, err
	}
	out := make([]domain.TriggerSubscription, 0, len(rows))
	for _, row := range rows {
		var params domain.Object
		decoder := json.NewDecoder(strings.NewReader(row.Parameters))
		decoder.UseNumber()
		if decoder.Decode(&params) != nil || params == nil {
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

const draftLifetime = 30 * time.Minute

func (s *Store) CreateTriggerDraft(ctx context.Context, sc domain.Scope, id domain.ID, draft domain.TriggerDraft) error {
	if uuid.Validate(sc.Tenant) != nil || uuid.Validate(sc.Account) != nil || uuid.Validate(draft.ID) != nil || id.Check("") != nil || !draft.Owned(sc, id, draft.ID) ||
		draft.Parameters == nil || draft.Properties == nil || draft.Credentials == nil {
		return domain.ErrInvalid
	}
	data, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	stored, err := s.Cache.SetNX(ctx, s.triggerDraftKey(draft.ID), data, draftLifetime).Result()
	if err == nil && !stored {
		return domain.ErrCredentialChanged
	}
	return err
}

// Use the release builder lock across the read, save and optional verification.
// A rejected edit remains available for correction. A successful build consumes
// the exact snapshot used to register the subscription.
func (s *Store) EditTriggerDraft(ctx context.Context, sc domain.Scope, id domain.ID, key string, patch domain.TriggerPatch, consume bool, after func(context.Context, domain.TriggerDraft) error) error {
	if uuid.Validate(key) != nil || consume && after == nil {
		return domain.ErrInvalid
	}
	lease, err := s.triggerLease(ctx, "trigger:subscription:builder:lock:"+key, 30*time.Second)
	if err != nil {
		return err
	}
	defer lease.Release()
	ctx = lease.Context
	d, err := s.TriggerDraft(ctx, sc, id, key)
	if err != nil {
		return err
	}
	if d == nil {
		return domain.ErrMissing
	}
	patch.Apply(d)
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if !lease.Renew() {
		return domain.ErrCredentialChanged
	}
	dataKey := s.triggerDraftKey(key)
	stored, err := s.Cache.SetXX(ctx, dataKey, raw, draftLifetime).Result()
	if err != nil {
		return err
	}
	if !stored {
		return domain.ErrMissing
	}
	if after != nil {
		if err = after(ctx, *d); err != nil {
			return err
		}
	}
	if consume {
		if !lease.Renew() {
			return domain.ErrCredentialChanged
		}
		return s.Cache.Del(ctx, dataKey).Err()
	}
	return nil
}

func (s *Store) triggerLease(ctx context.Context, key string, ttl time.Duration) (*db.Lease, error) {
	for {
		lease, err := db.TryLease(ctx, s.Cache, s.key(key), ttl)
		if err != nil || lease != nil {
			return lease, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
