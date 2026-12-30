package usecase

import (
	"context"
	"errors"
	"math"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// RenewDueTrigger checks both deadlines again under the same lease used
// by edits. The poller looks ahead for subscriptions, but only credentials
// rotate early. An OAuth failure does not suppress a due webhook renewal.
func (s *Service) RenewDueTrigger(ctx context.Context, ref domain.TriggerRef, now, credentialsLead, subscriptionLead int64) error {
	return s.Store.RenewTrigger(ctx, ref, func(ctx context.Context, lease domain.TriggerRenewal) error {
		row, err := lease.Load(ctx)
		if errors.Is(err, domain.ErrSubscriptionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var rotateErr error
		if row.Kind == "oauth2" && row.CredentialExpires != -1 && int64(row.CredentialExpires) <= now+credentialsLead {
			rotateErr = s.rotateTriggerToken(ctx, lease, row)
		}
		if row.Expires == -1 || int64(row.Expires) > now+subscriptionLead {
			return rotateErr
		}
		if err = lease.Ensure(); err != nil {
			return err
		}
		current, err := lease.Load(ctx)
		if err != nil {
			return errors.Join(rotateErr, err)
		}
		if current.Expires == -1 || int64(current.Expires) > now {
			return rotateErr
		}
		return errors.Join(rotateErr, s.extendTrigger(ctx, lease, current))
	})
}

func (s *Service) rotateTriggerToken(ctx context.Context, lease domain.TriggerRenewal, row domain.TriggerSubscription) error {
	id, err := domain.ParseID(row.Provider)
	if err != nil {
		return err
	}
	client, err := s.resolveClient(ctx, domain.Scope{Tenant: row.Tenant, Account: row.Owner}, domain.OAuthProvider{ID: id, Trigger: true})
	if errors.Is(err, domain.ErrTriggerOAuthClient) {
		// Existing grants may use the provider's default OAuth application.
		client.params = domain.Credentials{}
	} else if err != nil {
		return err
	}
	p := domain.TriggerProvider{ID: id, Identifier: client.meta.identifier, Declaration: domain.Object{"subscription_constructor": client.meta.provider.Declaration}}
	credentials, err := s.openTriggerFields(ctx, row.Tenant, p, row.Kind, row.Credentials)
	if err != nil {
		return err
	}
	if err = lease.Ensure(); err != nil {
		return err
	}
	client.dispatch.Credentials = credentials
	grant, err := s.Daemon.RefreshOAuth(ctx, client.dispatch, s.OAuthRedirect(row.Provider, true), client.params)
	if err != nil {
		return err
	}
	if grant.ExpiresAt < -1 || grant.ExpiresAt > math.MaxInt32 {
		return domain.ErrProtocol
	}
	if err = lease.Ensure(); err != nil {
		return err
	}
	sealed, err := s.sealTriggerFields(ctx, row.Tenant, p, row.Kind, grant.Credentials)
	if err != nil {
		return err
	}
	return lease.SaveCredentials(ctx, sealed, int32(grant.ExpiresAt))
}

func (s *Service) extendTrigger(ctx context.Context, lease domain.TriggerRenewal, row domain.TriggerSubscription) error {
	id, err := domain.ParseID(row.Provider)
	if err != nil {
		return err
	}
	p, err := s.Daemon.TriggerProvider(ctx, row.Tenant, id)
	if err != nil {
		return err
	}
	credentials, err := s.openTriggerFields(ctx, row.Tenant, p, row.Kind, row.Credentials)
	if err != nil {
		return err
	}
	props, err := s.openTriggerFields(ctx, row.Tenant, p, "properties", row.Properties)
	if err != nil {
		return err
	}
	if err = lease.Ensure(); err != nil {
		return err
	}
	old := domain.TriggerRegistration{Endpoint: s.TriggerURL(row.Endpoint), Parameters: row.Parameters, Properties: props, Expires: row.Expires}
	result, err := s.Daemon.RefreshTrigger(ctx, triggerActor(p, row, credentials), old)
	if err != nil {
		return err
	}
	if err = lease.Ensure(); err != nil {
		return err
	}
	sealed, err := s.sealTriggerFields(ctx, row.Tenant, p, "properties", result.Properties)
	if err != nil {
		return err
	}
	return lease.SaveProperties(ctx, sealed, result.Expires)
}
