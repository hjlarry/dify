package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/apispec"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) ParseAPI(ctx context.Context, raw, env string) (apispec.Result, error) {
	result, err := apispec.Parse(raw, env, func(target string) (string, error) {
		if s.FetchAPISchema == nil {
			return "", domain.ErrInvalid
		}
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return s.FetchAPISchema(limited, target)
	})
	if err != nil {
		return result, identity.Reject(400, "bad_request", "invalid schema")
	}
	return result, nil
}

func (s *Service) RemoteAPI(ctx context.Context, url, env string) (Object, error) {
	if s.FetchAPISchema == nil {
		return nil, domain.ErrInvalid
	}
	raw, err := s.FetchAPISchema(ctx, url)
	if err == nil {
		_, err = s.ParseAPI(ctx, raw, env)
	}
	if err != nil {
		return nil, identity.Reject(400, "bad_request", "invalid schema, please check the url you provided")
	}
	return Object{"schema": raw}, nil
}

func (s *Service) apiFields(ctx context.Context, tenant string, p domain.StoredProvider) (domain.Credentials, error) {
	return s.Vault.Decrypt(ctx, tenant, p.API.Credentials, []string{"api_key_value"})
}

func (s *Service) SaveAPI(ctx context.Context, sc domain.Scope, row domain.StoredProvider, original string, credentials domain.Credentials, env string) error {
	row.Name = strings.TrimSpace(row.Name)
	if row.Name == "" {
		return domain.ErrInvalid
	}
	kind, _ := credentials["auth_type"].(string)
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "none", "api_key_header", "api_key", "api_key_query":
	default:
		return identity.Reject(400, "bad_request", "invalid auth_type")
	}
	if _, exists := credentials["api_key_value"]; exists {
		if _, ok := credentials["api_key_value"].(string); !ok {
			return domain.ErrInvalid
		}
	}
	var previous *domain.StoredProvider
	if original != "" {
		current, err := s.Store.CustomAPI(ctx, sc.Tenant, original)
		if err != nil {
			return err
		}
		previous = &current
		plain, err := s.apiFields(ctx, sc.Tenant, current)
		if err != nil {
			return err
		}
		mask := plain.MaskTool([]string{"api_key_value"})
		if value, ok := credentials["api_key_value"].(string); ok && mask["api_key_value"] == value {
			credentials["api_key_value"] = plain["api_key_value"]
		}
	} else if row.API.Privacy == nil {
		empty := ""
		row.API.Privacy = &empty
	}
	result, err := s.ParseAPI(ctx, row.API.Schema, env)
	if err != nil {
		return err
	}
	ops, err := json.Marshal(result.Operations)
	if err != nil {
		return domain.ErrInvalid
	}
	row.Description = result.Description
	row.API.Tools, row.API.SchemaType = string(ops), result.SchemaType
	row.API.Credentials, err = s.Vault.Encrypt(ctx, sc.Tenant, credentials, []string{"api_key_value"})
	if err != nil {
		return err
	}
	return s.Store.SaveAPI(ctx, sc, row, previous)
}

func (s *Service) CustomAPI(ctx context.Context, sc domain.Scope, name string, toolsOnly bool) (Object, error) {
	p, err := s.Store.CustomAPI(ctx, sc.Tenant, name)
	if err != nil {
		return nil, err
	}
	result := Object{"labels": append([]string{}, p.Labels...)}
	if toolsOnly {
		if err := s.apiTools(ctx, sc.Tenant, p, result, false); err != nil {
			return nil, err
		}
		return result, nil
	}
	creds, err := s.apiFields(ctx, sc.Tenant, p)
	if err != nil {
		return nil, err
	}
	var tools []Object
	if json.Unmarshal([]byte(p.API.Tools), &tools) != nil {
		return nil, domain.ErrInvalid
	}
	result["schema_type"], result["schema"], result["tools"] = p.API.SchemaType, p.API.Schema, tools
	result["description"], result["icon"] = p.Description, toolIcon(p.Icon)
	result["privacy_policy"], result["custom_disclaimer"] = p.API.Privacy, p.API.Disclaimer
	result["credentials"] = creds.MaskTool([]string{"api_key_value"})
	return result, nil
}
