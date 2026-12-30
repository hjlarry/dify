package repo

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func triggerWriteError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		if pg.ConstraintName == "unique_trigger_provider" {
			return domain.ErrSubscriptionName
		}
		return domain.ErrSubscriptionChanged
	}
	return err
}

func triggerParameters(sub domain.TriggerSubscription) (string, error) {
	if sub.Name == "" || utf8.RuneCountInString(sub.Name) > 255 || sub.Parameters == nil {
		return "", domain.ErrSubscriptionInvalid
	}
	for _, raw := range []string{sub.Credentials, sub.Properties} {
		if len(raw) == 0 || raw[0] != '{' || !json.Valid([]byte(raw)) {
			return "", domain.ErrSubscriptionInvalid
		}
	}
	raw, err := json.Marshal(sub.Parameters)
	return string(raw), err
}

func (s *Store) CreateTriggerSubscription(ctx context.Context, sc domain.Scope, sub domain.TriggerSubscription) error {
	id, err := domain.ParseID(sub.Provider)
	if err != nil || id.String() != sub.Provider || uuid.Validate(sub.ID) != nil || sub.Tenant != sc.Tenant || sub.Owner != sc.Account ||
		uuid.Validate(sc.Tenant) != nil || uuid.Validate(sc.Account) != nil || sub.Endpoint == "" {
		return domain.ErrSubscriptionInvalid
	}
	params, err := triggerParameters(sub)
	if err != nil {
		return err
	}
	lease, err := s.triggerLease(ctx, "trigger_provider_create_lock:"+sub.Tenant+"_"+sub.Provider, 20*time.Second)
	if err != nil {
		return err
	}
	defer lease.Release()
	ctx = lease.Context
	return triggerWriteError(s.write(ctx, sc, func(q *sqlc.Queries) error {
		n, err := q.CountTriggerSubscriptions(ctx, sqlc.CountTriggerSubscriptionsParams{Tenant: sc.Tenant, Provider: sub.Provider})
		if err != nil {
			return err
		}
		if n >= 10 {
			return domain.ErrSubscriptionLimit
		}
		return q.AddTriggerSubscription(ctx, sqlc.AddTriggerSubscriptionParams{ID: sub.ID, Tenant: sub.Tenant, Actor: sub.Owner,
			Provider: sub.Provider, Endpoint: sub.Endpoint, Name: sub.Name, Parameters: params, Credentials: sub.Credentials, Properties: sub.Properties,
			Kind: sub.Kind, CredentialExpiresAt: sub.CredentialExpires, ExpiresAt: sub.Expires})
	}))
}

func (s *Store) requireTrigger(ctx context.Context, sc domain.Scope, id domain.ID, key string) (domain.TriggerSubscription, error) {
	rows, err := s.TriggerSubscriptions(ctx, sc, id, key)
	if err != nil {
		return domain.TriggerSubscription{}, err
	}
	if len(rows) != 1 {
		return domain.TriggerSubscription{}, domain.ErrSubscriptionNotFound
	}
	return rows[0], nil
}

// Remote effects run under the existing Redis lease with no SQL connection
// held. Recheck the visible row under lock before replacing its sealed fields.
func (s *Store) EditTriggerSubscription(ctx context.Context, sc domain.Scope, id domain.ID, key string, remove bool, mutate domain.TriggerMutation) error {
	if uuid.Validate(key) != nil || mutate == nil {
		return domain.ErrSubscriptionInvalid
	}
	if _, err := s.requireTrigger(ctx, sc, id, key); err != nil {
		return err
	}
	lease, err := s.triggerLease(ctx, "trigger_subscription_update_lock:"+sc.Tenant+"_"+key, time.Minute)
	if err != nil {
		return err
	}
	defer lease.Release()
	ctx = lease.Context
	ensure := func() error {
		if !lease.Renew() {
			return domain.ErrSubscriptionChanged
		}
		return nil
	}
	before, err := s.requireTrigger(ctx, sc, id, key)
	if err != nil {
		return err
	}
	next := before
	// Freeze nested parameters as well, independent of callback-side edits.
	original, err := json.Marshal(before.Parameters)
	if err != nil {
		return err
	}
	if err = mutate(ctx, &next, ensure); err != nil {
		return err
	}
	if err = ensure(); err != nil {
		return err
	}
	err = s.write(ctx, sc, func(q *sqlc.Queries) error {
		_, err := q.LockTriggerSubscription(ctx, sqlc.LockTriggerSubscriptionParams{Tenant: sc.Tenant, ID: key})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		latest, err := visibleSubscriptions(ctx, q, sc, id, key)
		if err != nil {
			return err
		}
		if len(latest) != 1 {
			return domain.ErrSubscriptionNotFound
		}
		current := latest[0]
		current.Workflows = before.Workflows
		raw, err := json.Marshal(current.Parameters)
		if err != nil {
			return err
		}
		before.Parameters, current.Parameters = nil, nil
		if string(original) != string(raw) || !reflect.DeepEqual(before, current) {
			return domain.ErrSubscriptionChanged
		}
		if remove {
			if err = q.RemoveTriggerBindings(ctx, sqlc.RemoveTriggerBindingsParams{Tenant: sc.Tenant, ID: key}); err != nil {
				return err
			}
			return checkWrite(q.RemoveTriggerSubscription(ctx, sqlc.RemoveTriggerSubscriptionParams{Tenant: sc.Tenant, ID: key}))
		}
		params, err := triggerParameters(next)
		if err != nil {
			return err
		}
		return checkWrite(q.ChangeTriggerSubscription(ctx, sqlc.ChangeTriggerSubscriptionParams{ID: key, Tenant: sc.Tenant, Name: next.Name,
			Parameters: params, Credentials: next.Credentials, Properties: next.Properties, CredentialExpiresAt: next.CredentialExpires, ExpiresAt: next.Expires}))
	})
	if err != nil {
		return triggerWriteError(err)
	}
	s.clearTrigger(ctx, before.Tenant, before.Provider, key)
	return nil
}
func (s *Store) clearTrigger(ctx context.Context, tenant, provider, key string) {
	for _, prefix := range []string{"trigger_credentials:tenant_id:" + tenant + ":provider_id:" + provider + ":credential_id:",
		"trigger_properties:tenant_id:" + tenant + ":provider_id:" + provider + ":subscription_id:"} {
		for _, suffix := range []string{"", ":snapshot"} {
			s.Cache.Del(ctx, s.key(prefix+key+suffix))
		}
	}
}
