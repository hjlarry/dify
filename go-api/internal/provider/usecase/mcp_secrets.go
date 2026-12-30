package usecase

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) mcpHeaders(ctx context.Context, tenant, raw string) (domain.Credentials, error) {
	headers, err := domain.ParseCredentials(raw)
	if err != nil {
		return nil, err
	}
	return s.Vault.Decrypt(ctx, tenant, raw, slices.Collect(maps.Keys(headers)))
}

func (s *Service) mcpClient(ctx context.Context, tenant, raw string) (domain.Credentials, bool, error) {
	stored, err := domain.ParseCredentials(raw)
	if err != nil {
		return nil, false, err
	}
	info, _ := stored["client_information"].(Object)
	dynamic, explicit := info["is_dynamic_registration"].(bool)
	client := domain.Credentials{}
	if id, _ := info["client_id"].(string); id != "" {
		client["client_id"] = id
	}
	if sealed, _ := info["encrypted_client_secret"].(string); sealed != "" {
		secret, err := s.OpenTenantString(ctx, tenant, sealed)
		if err != nil {
			return nil, false, err
		}
		client["client_secret"] = secret
	} else if secret, _ := info["client_secret"].(string); secret != "" {
		client["client_secret"] = secret
	}
	return client, !explicit || dynamic, nil
}

func (s *Service) mergeMCPHeaders(ctx context.Context, tenant, raw string, submitted map[string]string, changed bool) (string, error) {
	if len(submitted) == 0 {
		return "", nil
	}
	previous, err := s.mcpHeaders(ctx, tenant, raw)
	if err != nil {
		return "", err
	}
	mask := previous.MaskTool(slices.Collect(maps.Keys(previous)))
	next := domain.Credentials{}
	for k, value := range submitted {
		if value != "" && value == mask[k] {
			if changed {
				return "", domain.ErrInvalid
			}
			next[k] = previous[k]
		} else {
			next[k] = value
		}
	}
	return s.Vault.Encrypt(ctx, tenant, next, slices.Collect(maps.Keys(next)))
}

func (s *Service) mergeMCPClient(ctx context.Context, tenant, raw string, auth *MCPAuthentication, changed bool) (string, error) {
	if auth == nil || auth.ClientID == "" {
		if changed {
			return "", nil
		}
		return raw, nil
	}
	previous, _, err := s.mcpClient(ctx, tenant, raw)
	if err != nil {
		return "", err
	}
	mask := previous.MaskTool([]string{"client_id", "client_secret"})
	id := auth.ClientID
	if id == mask["client_id"] {
		if changed {
			return "", domain.ErrInvalid
		}
		id, _ = previous["client_id"].(string)
	}
	client := domain.MCPClient{ID: id}
	if auth.Secret != nil {
		secret := *auth.Secret
		if secret != "" && secret == mask["client_secret"] {
			if changed {
				return "", domain.ErrInvalid
			}
			secret, _ = previous["client_secret"].(string)
		}
		client.Secret = secret
	}
	return s.sealMCPClient(ctx, tenant, client, false)
}

func (s *Service) sealMCPClient(ctx context.Context, tenant string, client domain.MCPClient, dynamic bool) (string, error) {
	info := Object{"client_id": client.ID, "client_name": "Dify", "is_dynamic_registration": dynamic}
	if client.Secret != "" {
		var err error
		info["encrypted_client_secret"], err = s.SealTenantString(ctx, tenant, client.Secret)
		if err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(Object{"client_information": info})
	return string(encoded), err
}
