package usecase

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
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
	return s.resolveDeclaredTool(ctx, sc, p, name, credential)
}

func (s *Service) resolveDeclaredTool(ctx context.Context, sc domain.Scope, p domain.ToolProvider, name, credential string) (domain.ToolRequest, error) {
	var record domain.ToolCredential
	if len(p.Schema("api-key"))+len(p.Schema("oauth2")) > 0 {
		var err error
		record, err = s.toolCredential(ctx, sc, p.ID, credential)
		if err != nil {
			return domain.ToolRequest{}, err
		}
	}
	return s.prepareTool(ctx, sc, p, name, &record)
}

func (s *Service) toolCredential(ctx context.Context, sc domain.Scope, id domain.ID, credential string) (domain.ToolCredential, error) {
	rows, err := s.Store.ToolCredentials(ctx, sc, id, credential)
	if err != nil {
		return domain.ToolCredential{}, err
	}
	if len(rows) == 0 || credential != "" && rows[0].ID != credential {
		return domain.ToolCredential{}, domain.ErrCredentialMissing
	}
	return rows[0], nil
}

// ResolveTestTool checks one explicit, visible selection. It never substitutes
// a workspace default, nor returns a runtime secret after a failed check.
func (s *Service) ResolveTestTool(ctx context.Context, sc domain.Scope, id domain.ID, name, credential string, allowed []string) (domain.ToolRequest, *domain.CredentialCheck, error) {
	var empty domain.ToolRequest
	if uuid.Validate(credential) != nil {
		return empty, nil, domain.ErrCredentialMissing
	}
	record, err := s.toolCredential(ctx, sc, id, credential)
	if err != nil {
		return empty, nil, err
	}
	kind := record.Kind
	if !slices.Contains(allowed, kind) || kind != "api-key" && kind != "oauth2" {
		return empty, nil, domain.ErrCredentialType
	}
	p, err := s.Daemon.ToolProvider(ctx, sc.Tenant, id)
	if err != nil {
		return empty, nil, err
	}
	if len(p.Schema(kind)) == 0 {
		return empty, nil, domain.ErrCredentialType
	}
	req, err := s.prepareTool(ctx, sc, p, name, &record)
	if err != nil {
		return empty, nil, err
	}
	if record.ID != credential || record.Kind != kind {
		return empty, nil, domain.ErrCredentialType
	}
	check, err := s.Daemon.CheckTool(ctx, req.Dispatch)
	if err != nil {
		return empty, nil, err
	}
	// Recheck visibility and compare the exact post-refresh ciphertext after
	// the external operation, without holding a database lock across the call.
	current, err := s.toolCredential(ctx, sc, id, credential)
	if err != nil {
		return empty, nil, err
	}
	if current.Kind != kind {
		return empty, nil, domain.ErrCredentialType
	}
	if current.Sealed != record.Sealed {
		return empty, nil, domain.ErrCredentialChanged
	}
	if check.Status != "valid" && check.Status != "unsupported" {
		return empty, &check, domain.ErrValidation
	}
	return req, &check, nil
}

func (s *Service) prepareTool(ctx context.Context, sc domain.Scope, p domain.ToolProvider, name string, record *domain.ToolCredential) (domain.ToolRequest, error) {
	var req domain.ToolRequest
	declaration, err := p.Tool(name)
	if err != nil {
		return req, err
	}
	id := p.ID
	d := domain.Dispatch{ID: id, Identifier: p.Identifier, Tenant: sc.Tenant, User: sc.Account, CredentialType: "unauthorized", Credentials: domain.Credentials{}}
	if record.ID != "" {
		if err = s.checkCredential(ctx, record.ID, id.String(), commercial.ToolCredential, runtimePolicy); err != nil {
			return req, err
		}
		if record.NeedsRefresh() {
			if record.Kind != "oauth2" {
				return req, domain.ErrCredentials
			}
			*record, err = s.Store.RefreshTool(ctx, sc, id, record.ID, func(ctx context.Context, r domain.ToolCredential) (string, int64, error) {
				return s.refreshTool(ctx, sc, p, r)
			})
			if err != nil {
				return req, err
			}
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
		d.CredentialType, d.CredentialID = record.Kind, record.ID
	}
	return domain.ToolRequest{Dispatch: d, Tool: name, Parameters: domain.Object{}, Declaration: declaration}, nil
}

func (s *Service) BuiltinCredentials(ctx context.Context, sc domain.Scope, list []domain.ToolProvider) (map[domain.ID]domain.Credentials, error) {
	ids := make([]domain.ID, 0, len(list))
	for _, p := range list {
		if len(p.Schema("api-key"))+len(p.Schema("oauth2")) > 0 {
			ids = append(ids, p.ID)
		}
	}
	defaults, err := s.Store.ToolDefaults(ctx, sc, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[domain.ID]domain.Credentials, len(defaults))
	for _, p := range list {
		if row, ok := defaults[p.ID]; ok {
			masked, err := s.maskedTool(ctx, sc, p, row)
			if err != nil {
				return nil, err
			}
			out[p.ID] = masked
		}
	}
	return out, nil
}

func (s *Service) maskedTool(ctx context.Context, sc domain.Scope, p domain.ToolProvider, r domain.ToolCredential) (domain.Credentials, error) {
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
	return values.MaskTool(secrets), nil
}

func (s *Service) ToolCredentials(ctx context.Context, sc domain.Scope, p domain.ToolProvider) ([]domain.Object, error) {
	rows, err := s.Store.ToolCredentials(ctx, sc, p.ID, "")
	if err != nil {
		return nil, err
	}
	out := make([]domain.Object, 0, len(rows))
	for _, r := range rows {
		values, err := s.maskedTool(ctx, sc, p, r)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.Object{"id": r.ID, "provider": r.Provider, "name": r.Name, "credential_type": r.Kind, "is_default": r.Default, "credentials": values, "visibility": r.Visibility, "created_by": r.Owner, "partial_member_list": r.Members, "from_other_member": false})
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

func (s *Service) oauthClient(ctx context.Context, sc domain.Scope, p domain.ToolProvider) (domain.Credentials, error) {
	raw, custom, err := s.Store.ToolOAuthClient(ctx, sc.Tenant, p.ID)
	if err != nil {
		return nil, err
	}
	if custom {
		fields, err := p.Fields("client")
		if err != nil {
			return nil, err
		}
		return s.Vault.Decrypt(ctx, sc.Tenant, raw, domain.Secrets(fields))
	}
	manifest, err := s.Daemon.Manifest(ctx, sc.Tenant, p.Identifier)
	if err != nil {
		return nil, err
	}
	if manifest["verified"] != true {
		return domain.Credentials{}, nil
	}
	return s.Store.SystemToolOAuth(ctx, p.ID)
}

func (s *Service) refreshTool(ctx context.Context, sc domain.Scope, p domain.ToolProvider, current domain.ToolCredential) (string, int64, error) {
	fields, err := p.Fields(current.Kind)
	if err != nil {
		return "", 0, err
	}
	secrets := domain.Secrets(fields)
	data, err := s.Vault.Decrypt(ctx, sc.Tenant, current.Sealed, secrets)
	if err != nil {
		return "", 0, err
	}
	client, err := s.oauthClient(ctx, sc, p)
	if err != nil {
		return "", 0, err
	}
	redirect := strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/plugin/" + p.ID.String() + "/tool/callback"
	grant, err := s.Daemon.RefreshOAuth(ctx, domain.Dispatch{ID: p.ID, Identifier: p.Identifier, Tenant: sc.Tenant, User: current.Owner, Credentials: data}, redirect, client)
	if err != nil {
		return "", 0, err
	}
	refreshed, expires := grant.Credentials, grant.ExpiresAt
	if _, err = domain.Form(refreshed, fields, true); err != nil {
		return "", 0, domain.ErrCredentials
	}
	encrypted, err := s.Vault.Encrypt(ctx, sc.Tenant, refreshed, secrets)
	return encrypted, expires, err
}
