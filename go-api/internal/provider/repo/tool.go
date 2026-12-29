package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ToolCredentials(ctx context.Context, sc domain.Scope, id domain.ID, credential string) ([]domain.ToolCredential, error) {
	return toolCredentials(ctx, sqlc.New(s.Pool), sc, id, credential)
}

func toolCredentials(ctx context.Context, q *sqlc.Queries, sc domain.Scope, id domain.ID, credential string) ([]domain.ToolCredential, error) {
	if uuid.Validate(sc.Tenant) != nil || id.Check("") != nil || credential != "" && uuid.Validate(credential) != nil {
		return nil, domain.ErrInvalid
	}
	return visibleTools(ctx, q, sc, id.ToolNames(), credential)
}

// ToolDefaults uses the same visibility and default/oldest precedence as
// invocation. A short legacy provider name must resolve to this installation.
func (s *Store) ToolDefaults(ctx context.Context, sc domain.Scope, providers []domain.ID) (map[domain.ID]domain.ToolCredential, error) {
	byName := map[string]domain.ID{}
	names := make([]string, 0, len(providers))
	for _, id := range providers {
		if id.Check("") != nil {
			return nil, domain.ErrInvalid
		}
		for _, name := range id.ToolNames() {
			byName[name] = id
			names = append(names, name)
		}
	}
	out := map[domain.ID]domain.ToolCredential{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := visibleTools(ctx, sqlc.New(s.Pool), sc, names, "")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		id := byName[r.Provider]
		if _, ok := out[id]; !ok {
			out[id] = r
		}
	}
	return out, nil
}

func visibleTools(ctx context.Context, q *sqlc.Queries, sc domain.Scope, providers []string, credential string) ([]domain.ToolCredential, error) {
	rows, err := q.ToolCredentials(ctx, sqlc.ToolCredentialsParams{Tenant: sc.Tenant, Providers: providers, Actor: sc.Account, Credential: credential})
	if err != nil {
		return nil, err
	}
	result := make([]domain.ToolCredential, 0, len(rows))
	for _, r := range rows {
		result = append(result, domain.ToolCredential{ID: r.ID, Provider: r.Provider, Name: r.Name, Owner: r.OwnerID, Visibility: r.Visibility, Kind: r.CredentialType, ExpiresAt: r.ExpiresAt, Default: r.IsDefault, Members: r.Members, Sealed: r.Sealed})
	}
	return result, nil
}

func (s *Store) EditTool(ctx context.Context, sc domain.Scope, e domain.Edit, visibility string) (string, error) {
	return s.editTool(ctx, sc, e, visibility, "api-key", -1)
}

func (s *Store) CreateOAuthTool(ctx context.Context, sc domain.Scope, key domain.ID, sealed, visibility string, expires int64) (string, error) {
	e := domain.Edit{Action: domain.Create, Target: domain.Target{Provider: key}, Encrypted: sealed}
	return s.editTool(ctx, sc, e, visibility, "oauth2", expires)
}

func (s *Store) editTool(ctx context.Context, sc domain.Scope, e domain.Edit, visibility, kind string, expires int64) (string, error) {
	id := e.ID
	key := e.Target.Provider
	if uuid.Validate(sc.Account) != nil || !e.Target.Valid() || e.Target.Model != "" || utf8.RuneCountInString(e.Name) > 30 {
		return "", domain.ErrInvalid
	}
	err := s.write(ctx, sc, func(q *sqlc.Queries) error {
		var current domain.ToolCredential
		if e.Action != domain.Create {
			if id == "" {
				return domain.ErrInvalid
			}
			rows, err := toolCredentials(ctx, q, sc, key, id)
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return domain.ErrCredentialMissing
			}
			current = rows[0]
		}
		names := key.ToolNames()
		tenant := sc.Tenant
		switch e.Action {
		case domain.Remove:
			if err := checkWrite(q.DeleteToolCredential(ctx, sqlc.DeleteToolCredentialParams{Tenant: tenant, Provider: current.Provider, ID: id})); err != nil {
				return err
			}
			return q.DeleteToolCredentialPermissions(ctx, sqlc.DeleteToolCredentialPermissionsParams{Tenant: tenant, ID: id})
		case domain.Activate:
			return q.SelectToolCredential(ctx, sqlc.SelectToolCredentialParams{Tenant: tenant, Providers: names, ID: id})
		case domain.Update:
			if current.Kind != "api-key" || e.Encrypted == "" {
				return domain.ErrInvalid
			}
			if current.Sealed != e.Previous {
				return domain.ErrCredentialChanged
			}
			if e.Name == "" {
				e.Name = current.Name
			}
		case domain.Create:
			if id != "" || e.Encrypted == "" {
				return domain.ErrInvalid
			}
			if visibility == "" {
				visibility = "all_team_members"
			}
			if visibility != "all_team_members" && visibility != "only_me" {
				return domain.ErrInvalid
			}
		default:
			return domain.ErrInvalid
		}
		saved, err := q.ToolCredentialNames(ctx, sqlc.ToolCredentialNamesParams{Tenant: tenant, Providers: names})
		if err != nil {
			return err
		}
		label := "API KEY"
		if kind == "oauth2" {
			label = "AUTH"
		}
		next := 1
		for _, row := range saved {
			if row.ID != id && row.Name == e.Name && e.Name != "" {
				return domain.ErrInvalid
			}
			var n int
			if _, err := fmt.Sscanf(strings.TrimSpace(row.Name), label+" %d", &n); err == nil && n >= next {
				next = n + 1
			}
		}
		if e.Action == domain.Create {
			if len(saved) >= 100 {
				return domain.ErrInvalid
			}
			if e.Name == "" {
				e.Name = fmt.Sprintf(label+" %d", next)
			}
			id, err = q.CreateToolCredential(ctx, sqlc.CreateToolCredentialParams{Tenant: tenant, Providers: names, Provider: key.String(), Actor: sc.Account, Visibility: visibility, Sealed: e.Encrypted, Name: e.Name, Kind: kind, Expires: expires})
			return err
		}
		return checkWrite(q.UpdateToolCredential(ctx, sqlc.UpdateToolCredentialParams{Tenant: tenant, Provider: current.Provider, ID: id, Name: e.Name, Sealed: e.Encrypted, Previous: e.Previous}))
	})
	if err == nil && (e.Action == domain.Update || e.Action == domain.Remove) {
		s.invalidateTool(ctx, sc.Tenant, key, id)
	}
	return id, err
}

func toolError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrMissing
	}
	return err
}
func (s *Store) APITool(ctx context.Context, tenant, id string) (domain.APITool, error) {
	if uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return domain.APITool{}, domain.ErrInvalid
	}
	p, err := sqlc.New(s.Pool).APIToolProvider(ctx, sqlc.APIToolProviderParams{Tenant: tenant, ID: id})
	return domain.APITool{Name: p.Name, Description: p.Description, Tools: p.ToolsStr, Schema: p.Schema, SchemaType: p.SchemaTypeStr, Credentials: p.CredentialsStr}, toolError(err)
}
func (s *Store) MCPTool(ctx context.Context, tenant, id string) (domain.MCPTool, error) {
	if id == "" || uuid.Validate(tenant) != nil {
		return domain.MCPTool{}, domain.ErrInvalid
	}
	p, err := sqlc.New(s.Pool).MCPToolProvider(ctx, sqlc.MCPToolProviderParams{Tenant: tenant, ID: id})
	return domain.MCPTool{ID: p.ID, Name: p.Name, Server: p.ServerIdentifier, Authed: p.Authed, URL: p.ServerUrl, Tools: p.Tools, Mode: p.IdentityMode, Timeout: p.Timeout, ReadTimeout: p.SseReadTimeout, Credentials: p.Credentials, Headers: p.Headers}, toolError(err)
}
func (s *Store) WorkflowTool(ctx context.Context, tenant, id string) (domain.WorkflowTool, error) {
	if uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return domain.WorkflowTool{}, domain.ErrInvalid
	}
	rows, err := sqlc.New(s.Pool).WorkflowToolProvider(ctx, sqlc.WorkflowToolProviderParams{Tenant: tenant, ID: id})
	if err != nil {
		return domain.WorkflowTool{}, err
	}
	// Historical tool rows without a version use the app's published pointer.
	// An explicit version must resolve unambiguously, even after republishing.
	if len(rows) != 1 {
		return domain.WorkflowTool{}, domain.ErrMissing
	}
	p := rows[0]
	return domain.WorkflowTool{App: p.AppID, Workflow: p.WorkflowID, Name: p.Name, Description: p.Description, Parameters: p.ParameterConfiguration, Version: p.Version, Kind: p.Kind, Graph: p.Graph, Features: p.Features, Environment: p.EnvironmentVariables}, nil
}

func (s *Store) ToolOAuthClient(ctx context.Context, tenant string, id domain.ID) (string, bool, error) {
	if uuid.Validate(tenant) != nil || id.Check("") != nil {
		return "", false, domain.ErrInvalid
	}
	raw, err := sqlc.New(s.Pool).ToolOAuthClient(ctx, sqlc.ToolOAuthClientParams{Tenant: tenant, PluginID: id.Plugin, Provider: id.Name})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return raw, err == nil, err
}
