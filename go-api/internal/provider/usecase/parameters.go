package usecase

import (
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) DynamicOptions(ctx context.Context, sc domain.Scope, in domain.DynamicParameter) ([]domain.Object, error) {
	raw := in.Provider
	if !strings.Contains(raw, "/") {
		raw = in.Plugin + "/" + raw
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return nil, domain.ErrInvalid
	}
	if id.Plugin != in.Plugin {
		return nil, identity.Reject(400, "invalid_param", "Plugin unique identifier does not match X-Plugin-ID")
	}
	d := domain.Dispatch{Tenant: sc.Tenant, User: sc.Account, ID: id, CredentialType: "unauthorized", Credentials: domain.Credentials{}}
	switch in.Kind {
	case "tool":
		err = s.parameterTool(ctx, sc, &d, in.Credential)
	case "trigger":
		err = s.parameterTrigger(ctx, sc, &d, in)
	default:
		return nil, domain.ErrInvalid
	}
	if errors.Is(err, domain.ErrCredentialMissing) || errors.Is(err, domain.ErrMissing) {
		return nil, identity.Reject(400, "invalid_param", "Provider credential or subscription not found")
	}
	if err != nil {
		return nil, err
	}
	if d.Identifier == "" || d.ID.Check(d.Identifier) != nil {
		return nil, domain.ErrPluginIdentity
	}
	return s.Daemon.DynamicOptions(ctx, d, in.Action, in.Parameter)
}

func (s *Service) parameterTool(ctx context.Context, sc domain.Scope, d *domain.Dispatch, credential string) error {
	p, err := s.Daemon.ToolProvider(ctx, sc.Tenant, d.ID)
	if err != nil {
		return err
	}
	d.Identifier = p.Identifier
	if len(p.Schema("api-key"))+len(p.Schema("oauth2")) == 0 {
		return nil
	}
	record, err := s.toolCredential(ctx, sc, d.ID, credential)
	if err != nil {
		return err
	}
	if err = s.checkCredential(ctx, record.ID, d.ID.String(), commercial.ToolCredential, runtimePolicy); err != nil {
		return err
	}
	fields, err := p.Fields(record.Kind)
	if err != nil {
		return err
	}
	d.CredentialType = record.Kind
	d.Credentials, err = s.Vault.Decrypt(ctx, sc.Tenant, record.Sealed, domain.Secrets(fields))
	return err
}

func (s *Service) parameterTrigger(ctx context.Context, sc domain.Scope, d *domain.Dispatch, in domain.DynamicParameter) error {
	var row domain.TriggerSubscription
	var draft *domain.TriggerDraft
	var err error
	if in.Credential != "" && in.Values == nil {
		draft, err = s.Store.TriggerDraft(ctx, sc, d.ID, in.Credential)
		if err != nil {
			return err
		}
	}
	if draft == nil {
		rows, err := s.Store.TriggerSubscriptions(ctx, sc, d.ID, in.Credential)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return domain.ErrMissing
		}
		row = rows[0]
	}
	p, err := s.Daemon.TriggerProvider(ctx, sc.Tenant, d.ID)
	if err != nil {
		return err
	}
	d.Identifier = p.Identifier
	if draft != nil {
		if draft.Kind != "" {
			d.CredentialType = draft.Kind
		}
		d.Credentials = draft.Credentials
		return nil
	}
	if row.Kind != "" {
		d.CredentialType = row.Kind
	}
	d.Credentials, err = s.openTriggerFields(ctx, sc.Tenant, p, d.CredentialType, row.Credentials)
	if err != nil {
		return err
	}
	if in.Values != nil {
		// Preview only the submitted keys. Omitted credentials must not be reinserted.
		edits := maps.Clone(in.Values)
		for k, v := range edits {
			if v == domain.Hidden {
				edits[k] = d.Credentials[k]
			}
		}
		d.Credentials = edits
	}
	return nil
}

func (s *Service) openTriggerFields(ctx context.Context, tenant string, p domain.TriggerProvider, kind, raw string) (domain.Credentials, error) {
	fields, err := p.Fields(kind)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return nil, domain.ErrCredentials
	}
	return s.Vault.Decrypt(ctx, tenant, raw, domain.Secrets(fields))
}
