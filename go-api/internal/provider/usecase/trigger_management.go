package usecase

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) sealTriggerFields(ctx context.Context, tenant string, p domain.TriggerProvider, kind string, values domain.Credentials) (string, error) {
	fields, err := p.Fields(kind)
	if err != nil {
		return "", err
	}
	return s.Vault.Encrypt(ctx, tenant, values, domain.Secrets(fields))
}

func triggerActor(p domain.TriggerProvider, row domain.TriggerSubscription, credentials domain.Credentials) domain.Dispatch {
	return domain.Dispatch{ID: p.ID, Identifier: p.Identifier, Tenant: row.Tenant, User: row.Owner, Credentials: credentials, CredentialType: row.Kind}
}

func (s *Service) BuildTrigger(ctx context.Context, sc domain.Scope, id domain.ID, key string, edit domain.TriggerPatch) error {
	_, p, err := s.ownedTrigger(ctx, sc, id, key)
	if err != nil {
		return err
	}
	return s.Store.EditTriggerDraft(ctx, sc, id, key, edit, true, func(ctx context.Context, d domain.TriggerDraft) error {
		if d.Name == nil || *d.Name == "" || utf8.RuneCountInString(*d.Name) > 255 {
			return domain.ErrSubscriptionInvalid
		}
		kind, err := domain.TriggerKind(d.Kind)
		if err != nil {
			return err
		}
		row := domain.TriggerSubscription{ID: d.ID, Name: *d.Name, Tenant: d.Tenant, Provider: d.Provider, Owner: d.Owner, Endpoint: d.Endpoint,
			Parameters: d.Parameters, Kind: kind, Credentials: "{}", CredentialExpires: -1, Expires: d.Expires}
		if d.CredentialExpires != nil && *d.CredentialExpires != 0 {
			row.CredentialExpires = *d.CredentialExpires
		}
		properties := d.Properties
		if row.Kind != "unauthorized" {
			row.Credentials, err = s.sealTriggerFields(ctx, sc.Tenant, p, row.Kind, d.Credentials)
			if err != nil {
				return err
			}
			result, err := s.Daemon.Subscribe(ctx, triggerActor(p, row, d.Credentials), s.TriggerURL(row.Endpoint), row.Parameters)
			if err != nil {
				return domain.ErrSubscriptionProvider
			}
			row.Expires, properties = result.Expires, result.Properties
		}
		row.Properties, err = s.sealTriggerFields(ctx, sc.Tenant, p, "properties", properties)
		if err != nil {
			return err
		}
		return s.Store.CreateTriggerSubscription(ctx, sc, row)
	})
}

func (s *Service) ChangeTrigger(ctx context.Context, sc domain.Scope, provider domain.ID, key string, edit domain.TriggerPatch, remove bool) error {
	if !remove && (edit.Empty() || edit.Name != nil && (*edit.Name == "" || utf8.RuneCountInString(*edit.Name) > 255)) {
		return domain.ErrSubscriptionInvalid
	}
	return s.Store.EditTriggerSubscription(ctx, sc, provider, key, remove, func(ctx context.Context, row *domain.TriggerSubscription, ensure func() error) error {
		id, err := domain.ParseID(row.Provider)
		if err != nil || id.String() != row.Provider {
			return domain.ErrSubscriptionInvalid
		}
		p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, id)
		if err != nil {
			return err
		}
		endpoint := s.TriggerURL(row.Endpoint)
		if remove {
			// Dify deletes local bindings even when the external provider cannot
			// unsubscribe. It still requires a live lease and an unchanged row.
			if row.Kind == "unauthorized" {
				return nil
			}
			creds, err := s.openTriggerFields(ctx, sc.Tenant, p, row.Kind, row.Credentials)
			if err != nil {
				return nil
			}
			var props domain.Credentials
			if err := json.Unmarshal([]byte(row.Properties), &props); err != nil {
				return domain.ErrSubscriptionInvalid
			}
			if err := ensure(); err != nil {
				return err
			}
			_ = s.Daemon.Unsubscribe(ctx, triggerActor(p, *row, creds), domain.TriggerRegistration{Endpoint: endpoint, Parameters: row.Parameters, Properties: props, Expires: row.Expires})
			return nil
		}
		if edit.Name != nil {
			row.Name = *edit.Name
		}
		rename := edit.Name != nil && len(edit.Credentials)+len(edit.Parameters)+len(edit.Properties) == 0
		if rename || row.Kind == "unauthorized" {
			if edit.Properties == nil {
				return nil
			}
			original, err := s.openTriggerFields(ctx, sc.Tenant, p, "properties", row.Properties)
			if err != nil {
				return err
			}
			row.Properties, err = s.sealTriggerFields(ctx, sc.Tenant, p, "properties", restoreTriggerFields(edit.Properties, original))
			return err
		}
		return s.rebuildTrigger(ctx, p, row, edit, endpoint, ensure)
	})
}

func (s *Service) rebuildTrigger(ctx context.Context, p domain.TriggerProvider, row *domain.TriggerSubscription, edit domain.TriggerPatch, endpoint string, ensure func() error) error {
	creds, err := s.openTriggerFields(ctx, row.Tenant, p, row.Kind, row.Credentials)
	if err != nil {
		return err
	}
	props, err := s.openTriggerFields(ctx, row.Tenant, p, "properties", row.Properties)
	if err != nil {
		return err
	}
	next := creds
	if len(edit.Credentials) > 0 {
		next = restoreTriggerFields(edit.Credentials, creds)
	}
	sealed, err := s.sealTriggerFields(ctx, row.Tenant, p, row.Kind, next)
	if err != nil {
		return err
	}
	previous := domain.TriggerRegistration{Endpoint: endpoint, Parameters: row.Parameters, Properties: props, Expires: row.Expires}
	if err := ensure(); err != nil {
		return err
	}
	if err := s.Daemon.Unsubscribe(ctx, triggerActor(p, *row, creds), previous); err != nil {
		return domain.ErrSubscriptionProvider
	}
	if len(edit.Parameters) > 0 {
		row.Parameters = edit.Parameters
	}
	if err := ensure(); err != nil {
		return err
	}
	created, err := s.Daemon.Subscribe(ctx, triggerActor(p, *row, next), endpoint, row.Parameters)
	if err != nil {
		return domain.ErrSubscriptionProvider
	}
	row.Expires, row.Credentials = created.Expires, sealed
	row.Properties, err = s.sealTriggerFields(ctx, row.Tenant, p, "properties", restoreTriggerFields(created.Properties, props))
	return err
}
