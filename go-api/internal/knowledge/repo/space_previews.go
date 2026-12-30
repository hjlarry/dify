package repo

import (
	"context"
	"github.com/jackc/pgx/v5"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) QueryImagePreviews(ctx context.Context, tenant, actor string, ids []string) ([]domain.Upload, error) {
	rows, err := sqlc.New(s.Pool).SpaceQueryImagePreviews(ctx, sqlc.SpaceQueryImagePreviewsParams{Tenant: tenant, Actor: actor, Ids: ids})
	if err != nil {
		return nil, err
	}
	files := make([]domain.Upload, len(rows))
	for i, r := range rows {
		files[i] = domain.Upload{ID: r.ID, Name: r.Name, Media: r.Media, Size: int64(r.Size)}
	}
	return files, nil
}

// Admission is atomic across the batch. Lock in file order so overlapping
// requests can submit the same images in different orders.
func (s *Store) CheckQueryImages(ctx context.Context, c domain.Caller, control string, ids []string, mark bool) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > 4 {
		return domain.ErrProductRequest
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		role := "account"
		switch c.Role {
		case "dataset":
			role = "dataset_api_key"
			if _, err := q.AuthorizeProductKey(ctx, sqlc.AuthorizeProductKeyParams{Tenant: c.Tenant, Control: control, Credential: c.User}); err != nil {
				return missing(err, domain.ErrQueryImageMissing)
			}
		case "account":
		default:
			return domain.ErrQueryImageMissing
		}
		rows, err := q.LockSpaceQueryImages(ctx, sqlc.LockSpaceQueryImagesParams{Tenant: c.Tenant, Actor: c.User, Role: role, Ids: ids})
		if err != nil {
			return err
		}
		images := make(map[string]domain.Upload, len(rows))
		for _, row := range rows {
			images[row.ID] = domain.Upload{ID: row.ID, Media: row.Media, Size: int64(row.Size)}
		}
		var total int64
		for _, id := range ids {
			file, ok := images[id]
			if !ok {
				return domain.ErrQueryImageMissing
			}
			if _, err := file.QueryImageMetadata(); err != nil {
				return err
			}
			total += file.Size
		}
		if total > domain.QueryImagesTotal {
			return identity.Reject(413, "query_image_total_too_large", "Query images exceed aggregate max bytes 33554432")
		}
		if !mark {
			return nil
		}
		n, err := q.UseSpaceQueryImages(ctx, sqlc.UseSpaceQueryImagesParams{Tenant: c.Tenant, Actor: c.User, Role: role, Ids: ids})
		if err == nil && n != int64(len(ids)) {
			return domain.ErrQueryImageMissing
		}
		return err
	})
}
