package usecase

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Personal connections store one encrypted JSON document. Credentials like
// region and account identity must not remain in the surrounding row.
func (s *Service) sealConnection(ctx context.Context, tenant string, values provider.Credentials) (string, error) {
	if values == nil || s.Personal == nil || s.Personal.Vault == nil {
		return "", connection.ErrSecret
	}
	data, err := pyjson.CompactASCII(values)
	if err != nil {
		return "", connection.ErrSecret
	}
	sealed, err := s.Personal.SealTenantString(ctx, tenant, data)
	if err != nil || sealed == "" {
		return "", connection.ErrSecret
	}
	return sealed, nil
}

func (s *Service) openConnection(ctx context.Context, tenant, sealed string) (provider.Credentials, error) {
	if sealed == "" || s.Personal == nil || s.Personal.Vault == nil {
		return nil, connection.ErrSecret
	}
	raw, err := s.Personal.OpenTenantString(ctx, tenant, sealed)
	if err != nil || !json.Valid([]byte(raw)) {
		return nil, connection.ErrSecret
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var out provider.Credentials
	if d.Decode(&out) != nil || out == nil {
		return nil, connection.ErrSecret
	}
	return out, nil
}
