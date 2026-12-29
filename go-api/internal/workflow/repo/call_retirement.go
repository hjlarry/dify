package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type RetiredFile struct{ ID, Tenant, Native, Key string }

func (s Runs) RetiredCallFiles(ctx context.Context, after string) ([]RetiredFile, string, error) {
	if after == "" {
		after = uuid.Nil.String()
	}
	if s.Pool == nil || !domain.CallUUID(after) {
		return nil, "", domain.ErrCallFileDenied
	}
	rows, err := sqlc.New(s.Pool).RetiredCallFiles(ctx, after)
	if err != nil {
		return nil, "", err
	}
	files := make([]RetiredFile, len(rows))
	for i, row := range rows {
		files[i] = RetiredFile{ID: row.FileID, Tenant: row.Tenant, Native: row.Native, Key: row.FileKey}
	}
	next := ""
	if len(files) == 64 {
		next = files[len(files)-1].ID
	}
	return files, next, nil
}

func (s Runs) ForgetRetiredCallFile(ctx context.Context, f RetiredFile) (bool, error) {
	n, err := sqlc.New(s.Pool).ForgetRetiredCallFile(ctx, sqlc.ForgetRetiredCallFileParams{FileID: f.ID, Tenant: f.Tenant, Native: f.Native, ObjectKey: f.Key})
	return n == 1, err
}
