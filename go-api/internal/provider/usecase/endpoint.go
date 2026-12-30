package usecase

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// EndpointConfig always uses the supplied data. A cached value for an
// endpoint identity could outlive a credential change.
func (s *Service) EndpointConfig(ctx context.Context, tenant, identity, op string, data domain.Credentials, config []Object) (domain.Credentials, error) {
	if uuid.Validate(tenant) != nil || identity == "" || strings.ContainsRune(identity, 0) {
		return nil, domain.ErrInvalid
	}
	fields := map[string]bool{}
	for _, entry := range config {
		name, ok := entry["name"].(string)
		if !ok {
			return nil, domain.ErrInvalid
		}
		switch entry["type"] {
		case "secret-input", "text-input", "select", "boolean", "app-selector", "model-selector", "array[tools]":
			fields[name] = entry["type"] == "secret-input"
		default:
			return nil, domain.ErrInvalid
		}
	}
	if op == "clear" {
		return domain.Credentials{}, s.Store.ClearEndpointCache(ctx, tenant, identity)
	}
	if data == nil {
		return nil, domain.ErrInvalid
	}
	values := maps.Clone(data)
	var secrets []string
	for name, secret := range fields {
		if value, ok := values[name]; ok && secret {
			if op == "encrypt" && value == nil {
				values[name] = ""
			}
			secrets = append(secrets, name)
		}
	}
	switch op {
	case "encrypt":
		raw, err := s.Vault.Encrypt(ctx, tenant, values, secrets)
		if err != nil {
			return nil, err
		}
		return domain.ParseCredentials(raw)
	case "decrypt":
		raw, err := json.Marshal(values)
		if err != nil {
			return nil, domain.ErrInvalid
		}
		return s.Vault.Decrypt(ctx, tenant, string(raw), secrets)
	default:
		return nil, domain.ErrInvalid
	}
}
