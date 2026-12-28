package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	apps "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// A continued conversation pins its original model configuration even after
// the app publishes a new one. A missing pin must never fall back to latest.
func (s Store) ModelConfig(ctx context.Context, t domain.Turn, pin string) (string, []byte, error) {
	if !t.Caller.Valid() || !t.Fresh && uuid.Validate(pin) != nil || t.Fresh && pin != "" {
		return "", nil, domain.ErrConfig
	}
	row, err := sqlc.New(s.Pool).DirectModelConfig(ctx, sqlc.DirectModelConfigParams{Tenant: t.Tenant, App: t.App, Pinned: pin, Mode: t.Mode})
	if err != nil {
		return "", nil, noRow(err, domain.ErrConfig)
	}
	var fields apps.View
	if json.Unmarshal(row.Config, &fields) != nil {
		return "", nil, domain.ErrConfig
	}
	decoded, err := apps.DecodeModelColumns(fields, true)
	if err != nil {
		return "", nil, domain.ErrConfig
	}
	raw, err := json.Marshal(decoded)
	return row.ID, raw, err
}
