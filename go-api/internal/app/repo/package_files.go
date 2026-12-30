package repo

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) registerPackageFiles(ctx context.Context, q *sqlc.Queries, sc domain.Scope, files []domain.PackageFile) error {
	locked := false
	for _, f := range files {
		if f.Invalid != "" {
			continue
		}
		if !f.OwnedBy(sc.Tenant) || f.Size < 0 || f.Size > math.MaxInt32 || s.Objects == nil {
			return domain.ErrInvalid
		}
		if !locked {
			if err := q.LockPackageImport(ctx, f.ID); err != nil {
				return err
			}
			locked = true
		}
		var err error
		if f.IsUpload() {
			_, err = q.CreateUpload(ctx, sqlc.CreateUploadParams{FileID: f.ID, Tenant: sc.Tenant, Storage: s.Objects.Kind(), ObjectKey: f.Key, Name: f.Name, Size: int32(f.Size), Extension: f.Extension, Media: f.MIME, Role: "account", Actor: sc.Account, Digest: f.Hash})
		} else {
			err = q.StoreSkillBlob(ctx, sqlc.StoreSkillBlobParams{FileID: f.ID, Tenant: sc.Tenant, Account: sc.Account, StorageKey: f.Key, Name: f.Name, Mimetype: f.MIME, Size: int32(f.Size)})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// DiscardPackageFiles is only for newly staged files. An interrupted COMMIT
// may have succeeded. Serialize with that import and keep all registered keys.
func (s *Store) DiscardPackageFiles(ctx context.Context, sc domain.Scope, files []domain.PackageFile) {
	if s.Objects == nil {
		return
	}
	pending := map[string]bool{}
	var ids []string
	for _, f := range files {
		if f.Invalid == "" && f.OwnedBy(sc.Tenant) {
			pending[f.Key] = true
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err := pgx.BeginFunc(cleanup, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockPackageImport(cleanup, ids[0]); err != nil {
			return err
		}
		keys, err := q.RegisteredPackageFiles(cleanup, sqlc.RegisteredPackageFilesParams{Tenant: sc.Tenant, Ids: ids})
		for _, key := range keys {
			delete(pending, key)
		}
		return err
	})
	if err == nil {
		for key := range pending {
			_ = s.Objects.Remove(cleanup, key)
		}
	}
}
