package usecase

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) ResolveTool(ctx context.Context, sc domain.Scope, id domain.ID, name, credential string) (domain.ToolRequest, error) {
	var req domain.ToolRequest
	if credential != "" && uuid.Validate(credential) != nil {
		return req, domain.ErrInvalid
	}
	p, err := s.Daemon.ToolProvider(ctx, sc.Tenant, id)
	if err != nil {
		return req, err
	}
	if _, err := p.Tool(name); err != nil {
		return req, err
	}
	d := domain.Dispatch{ID: id, Identifier: p.Identifier, Tenant: sc.Tenant, User: sc.Account, CredentialType: "unauthorized", Credentials: domain.Credentials{}}
	if len(p.Schema("api-key"))+len(p.Schema("oauth2")) > 0 {
		rows, err := s.Store.ToolCredentials(ctx, sc, id, credential)
		if err != nil {
			return req, err
		}
		if len(rows) == 0 {
			return req, domain.ErrCredentialMissing
		}
		record := rows[0]
		if record.ExpiresAt != -1 && record.ExpiresAt-60 < time.Now().Unix() {
			return req, domain.ErrCredentials
		}
		fields, err := p.Fields(record.Kind)
		if err != nil {
			return req, err
		}
		d.Credentials, err = s.Vault.Decrypt(ctx, sc.Tenant, record.Sealed, domain.Secrets(fields))
		if err != nil {
			return req, err
		}
		if _, err = domain.Form(d.Credentials, fields, true); err != nil {
			return req, domain.ErrCredentials
		}
		d.CredentialType = record.Kind
	}
	return domain.ToolRequest{Dispatch: d, Tool: name, Parameters: domain.Object{}}, nil
}

func (s *Service) ToolCredentials(ctx context.Context, sc domain.Scope, p domain.ToolProvider) ([]domain.Object, error) {
	rows, err := s.Store.ToolCredentials(ctx, sc, p.ID, "")
	if err != nil {
		return nil, err
	}
	out := make([]domain.Object, 0, len(rows))
	for _, r := range rows {
		fields, err := p.Fields(r.Kind)
		if err != nil {
			return nil, err
		}
		secrets := domain.Secrets(fields)
		decrypted, err := s.Vault.Decrypt(ctx, sc.Tenant, r.Sealed, secrets)
		if err != nil {
			return nil, err
		}
		values, err := domain.Form(decrypted, fields, false)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.Object{"id": r.ID, "provider": r.Provider, "name": r.Name, "credential_type": r.Kind, "is_default": r.Default, "credentials": values.MaskTool(secrets), "visibility": r.Visibility, "created_by": r.Owner, "partial_member_list": r.Members, "from_other_member": false})
	}
	return out, nil
}

func (s *Service) SaveTool(ctx context.Context, sc domain.Scope, e domain.Edit, visibility string, input domain.Credentials) (string, error) {
	id := e.Target.Provider
	if e.Action == domain.Remove || e.Action == domain.Activate {
		return s.Store.EditTool(ctx, sc, e, "")
	}
	if e.Action == domain.Update {
		if e.ID == "" {
			return "", domain.ErrInvalid
		}
		rows, err := s.Store.ToolCredentials(ctx, sc, id, e.ID)
		if err != nil {
			return "", err
		}
		if len(rows) != 1 || rows[0].Kind != "api-key" {
			return "", domain.ErrCredentialMissing
		}
		e.Previous = rows[0].Sealed
		if input == nil && e.Name != "" {
			e.Encrypted = e.Previous
			return s.Store.EditTool(ctx, sc, e, "")
		}
	} else if e.Action != domain.Create || e.ID != "" || visibility != "" && visibility != "only_me" && visibility != "all_team_members" {
		return "", domain.ErrInvalid
	}
	if input == nil {
		return "", domain.ErrInvalid
	}
	p, err := s.Daemon.ToolProvider(ctx, sc.Tenant, id)
	if err != nil {
		return "", err
	}
	fields, err := p.Fields("api-key")
	if err != nil {
		return "", err
	}
	secrets := domain.Secrets(fields)
	values, err := domain.Form(input, fields, true)
	if err != nil {
		return "", err
	}
	var old domain.Credentials
	if e.Previous != "" {
		old, err = s.Vault.Decrypt(ctx, sc.Tenant, e.Previous, secrets)
		if err != nil {
			return "", err
		}
	}
	values, err = values.Restore(old, secrets)
	if err != nil {
		return "", err
	}
	err = s.Daemon.ValidateTool(ctx, domain.Dispatch{Tenant: sc.Tenant, User: sc.Account, ID: id, Identifier: p.Identifier, Credentials: values})
	if err != nil {
		return "", err
	}
	e.Encrypted, err = s.Vault.Encrypt(ctx, sc.Tenant, values, secrets)
	if err != nil {
		return "", err
	}
	return s.Store.EditTool(ctx, sc, e, visibility)
}
