package usecase

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// SealTenantString writes the single encrypted token used by legacy text columns.
func (s *Service) SealTenantString(ctx context.Context, tenant, value string) (string, error) {
	encoded, err := s.Vault.Encrypt(ctx, tenant, domain.Credentials{"value": value}, []string{"value"})
	if err != nil {
		return "", err
	}
	var out map[string]string
	if json.Unmarshal([]byte(encoded), &out) != nil {
		return "", domain.ErrCredentials
	}
	return out["value"], nil
}

func (s *Service) OpenTenantString(ctx context.Context, tenant, value string) (string, error) {
	raw, _ := json.Marshal(map[string]string{"value": value})
	out, err := s.Vault.Decrypt(ctx, tenant, string(raw), []string{"value"})
	if err != nil {
		return "", err
	}
	text, ok := out["value"].(string)
	if !ok {
		return "", domain.ErrCredentials
	}
	return text, nil
}
