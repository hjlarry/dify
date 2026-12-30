package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) DueTriggers(ctx context.Context, credentialsDue, subscriptionDue int64, after string, batch int32) ([]domain.TriggerRef, error) {
	rows, err := sqlc.New(s.Pool).DueTriggerSubscriptions(ctx, sqlc.DueTriggerSubscriptionsParams{CredentialsDue: credentialsDue, SubscriptionDue: subscriptionDue, AfterID: after, Batch: batch})
	if err != nil {
		return nil, err
	}
	refs := make([]domain.TriggerRef, len(rows))
	for i, row := range rows {
		refs[i] = domain.TriggerRef{Tenant: row.Tenant, ID: row.Subscription}
	}
	return refs, nil
}

type triggerRenewal struct {
	store             *Store
	reservation, edit *db.Lease
	key               sqlc.TriggerRenewalSnapshotParams
	snapshot          *sqlc.TriggerRenewalSnapshotRow
}

// Honor both keys during cutover. A subscription may already have been
// reserved by the 1.21.1 poller or be undergoing a console edit.
func (s *Store) RenewTrigger(ctx context.Context, ref domain.TriggerRef, renew func(context.Context, domain.TriggerRenewal) error) error {
	if uuid.Validate(ref.ID) != nil || uuid.Validate(ref.Tenant) != nil {
		return domain.ErrInvalid
	}
	suffix := ref.Tenant + "_" + ref.ID
	reservation, err := db.TryLease(ctx, s.Cache, s.key("trigger_provider_refresh_lock:"+suffix), 5*time.Minute)
	if err != nil || reservation == nil {
		return err
	}
	defer reservation.Release()
	edit, err := s.triggerLease(reservation.Context, "trigger_subscription_update_lock:"+suffix, time.Minute)
	if err != nil {
		return err
	}
	defer edit.Release()
	return renew(edit.Context, &triggerRenewal{store: s, reservation: reservation, edit: edit, key: sqlc.TriggerRenewalSnapshotParams{Tenant: ref.Tenant, Subscription: ref.ID}})
}

func (r *triggerRenewal) Ensure() error {
	if !r.reservation.Renew() || !r.edit.Renew() {
		return domain.ErrSubscriptionChanged
	}
	return nil
}

func (r *triggerRenewal) Load(ctx context.Context) (domain.TriggerSubscription, error) {
	r.snapshot = nil
	row, err := sqlc.New(r.store.Pool).TriggerRenewalSnapshot(ctx, r.key)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TriggerSubscription{}, domain.ErrSubscriptionNotFound
	}
	if err != nil {
		return domain.TriggerSubscription{}, err
	}
	var params domain.Object
	dec := json.NewDecoder(strings.NewReader(row.Parameters))
	dec.UseNumber()
	if dec.Decode(&params) != nil || params == nil {
		return domain.TriggerSubscription{}, domain.ErrInvalid
	}
	r.snapshot = &row
	return domain.TriggerSubscription{Tenant: r.key.Tenant, ID: r.key.Subscription, Owner: row.OwnerID, Provider: row.ProviderID, Endpoint: row.EndpointID, Kind: row.CredentialType,
		Parameters: params, Credentials: row.Credentials, Properties: row.Properties, Expires: row.ExpiresAt, CredentialExpires: row.CredentialExpiresAt}, nil
}

func (r *triggerRenewal) SaveCredentials(ctx context.Context, value string, expires int32) error {
	return r.save(ctx, value, expires, true)
}
func (r *triggerRenewal) SaveProperties(ctx context.Context, value string, expires int32) error {
	return r.save(ctx, value, expires, false)
}

// Compare only provider inputs, under the row lock. In particular a rename
// must never discard a freshly rotated, single-use refresh token.
func (r *triggerRenewal) save(ctx context.Context, value string, expires int32, credentials bool) error {
	previous := r.snapshot
	r.snapshot = nil
	if previous == nil || !strings.HasPrefix(value, "{") || !json.Valid([]byte(value)) {
		return domain.ErrInvalid
	}
	tenant, id := r.key.Tenant, r.key.Subscription
	err := pgx.BeginFunc(ctx, r.store.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.LockTriggerSubscription(ctx, sqlc.LockTriggerSubscriptionParams{Tenant: tenant, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrSubscriptionChanged
		}
		if err != nil {
			return err
		}
		row, err := q.TriggerRenewalSnapshot(ctx, r.key)
		if err != nil {
			return err
		}
		if row.OwnerID != previous.OwnerID || row.ProviderID != previous.ProviderID || row.CredentialType != previous.CredentialType || row.Credentials != previous.Credentials {
			return domain.ErrSubscriptionChanged
		}
		if err = r.Ensure(); err != nil {
			return err
		}
		if credentials {
			if row.CredentialExpiresAt != previous.CredentialExpiresAt {
				return domain.ErrSubscriptionChanged
			}
			return checkWrite(q.RenewTriggerCredentials(ctx, sqlc.RenewTriggerCredentialsParams{Tenant: tenant, Subscription: id, Credentials: value, Expires: expires}))
		}
		if row.EndpointID != previous.EndpointID || row.Parameters != previous.Parameters || row.Properties != previous.Properties || row.ExpiresAt != previous.ExpiresAt {
			return domain.ErrSubscriptionChanged
		}
		return checkWrite(q.RenewTriggerProperties(ctx, sqlc.RenewTriggerPropertiesParams{Tenant: tenant, Subscription: id, Properties: value, Expires: expires}))
	})
	if err == nil {
		r.store.clearTrigger(ctx, tenant, previous.ProviderID, id)
	}
	return err
}
