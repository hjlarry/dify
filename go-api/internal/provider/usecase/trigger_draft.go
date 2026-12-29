package usecase

import (
	"context"
	"maps"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

var ErrSubscriptionNotFound = identity.Reject(404, "trigger_subscription_not_found", "The trigger subscription does not exist in this workspace and provider.")

func (s *Service) CreateTriggerDraft(ctx context.Context, sc domain.Scope, id domain.ID, raw string) (Object, error) {
	kind, err := domain.TriggerKind(raw)
	if err != nil {
		return nil, err
	}
	p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, id)
	if err != nil {
		return nil, err
	}
	draft := p.NewDraft(sc, uuid.NewString(), kind)
	out, err := draft.View(p, s.TriggerURL(draft.Endpoint))
	if err != nil {
		return nil, err
	}
	return out, s.Store.CreateTriggerDraft(ctx, sc, id, draft)
}

func (s *Service) ownedTrigger(ctx context.Context, sc domain.Scope, id domain.ID, key string) (*domain.TriggerDraft, domain.TriggerProvider, error) {
	d, err := s.Store.TriggerDraft(ctx, sc, id, key)
	if err != nil {
		return nil, domain.TriggerProvider{}, err
	}
	if d == nil {
		return nil, domain.TriggerProvider{}, ErrSubscriptionNotFound
	}
	p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, id)
	return d, p, err
}

func (s *Service) TriggerDraft(ctx context.Context, sc domain.Scope, id domain.ID, key string) (Object, error) {
	d, p, err := s.ownedTrigger(ctx, sc, id, key)
	if err != nil {
		return nil, err
	}
	return d.View(p, s.TriggerURL(d.Endpoint))
}

func (s *Service) validateTrigger(ctx context.Context, sc domain.Scope, p domain.TriggerProvider, creds domain.Credentials) error {
	fields, err := p.Fields("api-key")
	if err != nil {
		return err
	}
	for _, field := range fields {
		if _, ok := creds[field.Key]; !ok && field.Required {
			return domain.ErrValidation
		}
	}
	return s.Daemon.ValidateTrigger(ctx, domain.Dispatch{ID: p.ID, Identifier: p.Identifier, Tenant: sc.Tenant, User: sc.Account, Credentials: creds, CredentialType: "api-key"})
}

func (s *Service) EditTriggerDraft(ctx context.Context, sc domain.Scope, id domain.ID, key string, edit domain.TriggerPatch, verify bool) (Object, error) {
	_, p, err := s.ownedTrigger(ctx, sc, id, key)
	if err != nil {
		return nil, err
	}
	var out Object
	err = s.Store.EditTriggerDraft(ctx, sc, id, key, edit, false, func(ctx context.Context, d domain.TriggerDraft) error {
		if !verify {
			view, err := d.View(p, s.TriggerURL(d.Endpoint))
			out = view
			return err
		}
		verified := true
		switch d.Kind {
		case "api-key":
			if err := s.validateTrigger(ctx, sc, p, d.Credentials); err != nil {
				return err
			}
		case "oauth2":
			verified = len(d.Credentials) > 0
		}
		out = Object{"verified": verified}
		return nil
	})
	return out, err
}

func restoreTriggerFields(values, original domain.Credentials) domain.Credentials {
	out := maps.Clone(values)
	for k, v := range out {
		if v == domain.Hidden {
			old, ok := original[k]
			if !ok {
				old = "[__UNKNOWN__]"
			}
			out[k] = old
		}
	}
	return out
}

func (s *Service) VerifyTriggerSubscription(ctx context.Context, sc domain.Scope, id domain.ID, key string, values domain.Credentials) error {
	rows, err := s.Store.TriggerSubscriptions(ctx, sc, id, key)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return ErrSubscriptionNotFound
	}
	row := rows[0]
	if row.Kind != "api-key" {
		return nil
	}
	p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, id)
	if err != nil {
		return err
	}
	original, err := s.openTriggerFields(ctx, sc.Tenant, p, row.Kind, row.Credentials)
	if err != nil {
		return err
	}
	return s.validateTrigger(ctx, sc, p, restoreTriggerFields(values, original))
}
