package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) ActivateForEnterprise(ctx context.Context, tenant, provider, credential string, target domain.Target) error {
	id, err := domain.ParseID(provider)
	if err != nil {
		return domain.ErrMissing
	}
	providers, err := s.Daemon.Providers(ctx, tenant)
	if err != nil {
		return err
	}
	p, err := domain.Find(providers, id)
	if err != nil {
		return err
	}
	target.Provider = p.ID
	return s.Store.ActivateForEnterprise(ctx, tenant, target, credential)
}

type RuntimeCredential struct {
	ID       string             `json:"credential_id"`
	Kind     string             `json:"kind"`
	Provider string             `json:"provider"`
	Values   domain.Credentials `json:"values"`
}

func (c RuntimeCredential) missing() error {
	return identity.Reject(404, "not_found", "credential '"+c.ID+"' not found")
}
func (c RuntimeCredential) decryptFailed() error {
	return identity.Reject(400, "bad_request", "credential '"+c.ID+"' decrypt failed")
}

func (s *Service) runtimeModel(ctx context.Context, tenant, id string, ref RuntimeCredential, models []domain.Provider) (string, []domain.Field, error) {
	providerID, parseErr := domain.ParseID(ref.Provider)
	p, err := domain.Find(models, providerID)
	if parseErr != nil || err != nil {
		return "", nil, identity.Reject(404, "not_found", "provider '"+ref.Provider+"' not found")
	}
	raw, err := s.Store.RuntimeProviderCredential(ctx, tenant, p.ID, id)
	if err != nil {
		return "", nil, err
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") || !json.Valid([]byte(raw)) {
		return "", nil, identity.Reject(400, "bad_request", "credential '"+ref.ID+"' has invalid config")
	}
	if p.Declaration["provider_credential_schema"] == nil {
		return raw, nil, nil
	}
	fields, err := p.Fields(false)
	if err != nil {
		return "", nil, ref.decryptFailed()
	}
	return raw, fields, nil
}

func (s *Service) runtimeTool(ctx context.Context, tenant, id string, ref RuntimeCredential) (string, []domain.Field, error) {
	notFound := identity.Reject(404, "not_found", "tool provider '"+ref.Provider+"' not found")
	tool, err := domain.ToolID(ref.Provider)
	if err != nil {
		return "", nil, notFound
	}
	p, err := s.Daemon.ToolProvider(ctx, tenant, tool)
	if err != nil {
		return "", nil, notFound
	}
	cred, err := s.Store.RuntimeBuiltinCredential(ctx, tenant, ref.Provider, id)
	if err != nil {
		return "", nil, err
	}
	raw := strings.TrimSpace(cred.Sealed)
	if raw == "" {
		raw = "{}"
	}
	fields, err := p.Fields(cred.Kind)
	if err != nil || !strings.HasPrefix(raw, "{") {
		return "", nil, ref.decryptFailed()
	}
	return raw, fields, nil
}

// ResolveRuntimeCredentials is only for authenticated Enterprise deployments.
// Do not cache plaintext, mutate the input, or return a partial batch.
func (s *Service) ResolveRuntimeCredentials(ctx context.Context, tenant string, refs []RuntimeCredential) ([]RuntimeCredential, error) {
	out := make([]RuntimeCredential, 0, len(refs))
	workspace, tenantErr := uuid.Parse(tenant)
	var models []domain.Provider
	for _, ref := range refs {
		if ref.Kind != "model" && ref.Kind != "tool" {
			return nil, identity.Reject(400, "bad_request", "unsupported credential kind '"+ref.Kind+"'")
		}
		id, err := uuid.Parse(ref.ID)
		if err != nil || tenantErr != nil {
			return nil, ref.missing()
		}
		var raw string
		var fields []domain.Field
		if ref.Kind == "model" {
			if models == nil {
				models, err = s.Daemon.Providers(ctx, workspace.String())
				if err != nil {
					return nil, err
				}
			}
			raw, fields, err = s.runtimeModel(ctx, workspace.String(), id.String(), ref, models)
		} else {
			raw, fields, err = s.runtimeTool(ctx, workspace.String(), id.String(), ref)
		}
		if errors.Is(err, domain.ErrCredentialMissing) {
			return nil, ref.missing()
		}
		if err != nil {
			return nil, err
		}
		ref.Values, err = s.Vault.Decrypt(ctx, workspace.String(), raw, domain.Secrets(fields))
		if err != nil {
			return nil, ref.decryptFailed()
		}
		out = append(out, ref)
	}
	return out, nil
}
