package repo

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CleanupStatus(ctx context.Context, tenant, request string) (control.Record, error) {
	r, err := sqlc.New(s.Pool).CleanupAuthorizationStatus(ctx, sqlc.CleanupAuthorizationStatusParams{Tenant: tenant, Request: request})
	if err != nil {
		return nil, missing(err, errors.New("KnowledgeFS cleanup authorization not found"))
	}
	var row control.Record
	if err = readEvidence(r.Evidence, &row); err != nil {
		return nil, err
	}
	return control.CleanupStatus(row, r.IrreversibleCleanupAt.Time)
}
