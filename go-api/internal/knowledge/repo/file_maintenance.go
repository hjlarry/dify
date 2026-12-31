package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) UnregisteredObjects(ctx context.Context, keys []string) ([]string, error) {
	return sqlc.New(s.Pool).UnregisteredObjects(ctx, keys)
}

type OrphanRecordPlan struct {
	messages   []sqlc.DanglingMessageFilesRow
	uploads    [][]sqlc.UploadMaintenancePageRow
	Incomplete int
}

func (p OrphanRecordPlan) MessageIDs() []string {
	ids := make([]string, len(p.messages))
	for i, r := range p.messages {
		ids[i] = r.ID
	}
	return ids
}
func (p OrphanRecordPlan) UploadIDs() []string {
	var ids []string
	for _, batch := range p.uploads {
		for _, r := range batch {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func (s *Store) OrphanRecords(ctx context.Context) (plan OrphanRecordPlan, err error) {
	q := sqlc.New(s.Pool)
	plan.messages, err = q.DanglingMessageFiles(ctx)
	if err != nil {
		return plan, err
	}
	cursor := sqlc.UploadMaintenancePageParams{AfterTenant: uuid.Nil.String(), AfterFile: uuid.Nil.String()}
	for {
		page, err := q.UploadMaintenancePage(ctx, cursor)
		if err != nil || len(page) == 0 {
			return plan, err
		}
		for len(page) > 0 {
			tenant := page[0].Tenant
			n := 1
			for n < len(page) && n < 100 && page[n].Tenant == tenant {
				n++
			}
			batch := page[:n]
			page = page[n:]
			cursor.AfterTenant, cursor.AfterFile = tenant, batch[n-1].ID
			objects := make(map[string]string, n)
			ids := make([]string, n)
			for i, r := range batch {
				objects[r.ID] = r.ObjectKey
				ids[i] = r.ID
			}
			free, err := s.withoutOwners(ctx, q, tenant, ids, objects, previewOrphans)
			if errors.Is(err, errIncompleteOwnerScan) {
				plan.Incomplete += n
				continue
			}
			if err != nil {
				return plan, err
			}
			if len(free) > 0 {
				filtered := slices.DeleteFunc(batch, func(row sqlc.UploadMaintenancePageRow) bool { return !slices.Contains(free, row.ID) })
				plan.uploads = append(plan.uploads, filtered)
			}
		}
	}
}

type RemovedRecords struct{ Messages, Uploads, Incomplete int }

// Apply only candidates from the confirmed plan. Ignore a replaced link or
// changed upload and keep locked rows for a future run. No blob deletes.
func (s *Store) ClearOrphanRecords(ctx context.Context, plan OrphanRecordPlan) (out RemovedRecords, err error) {
	for batch := range slices.Chunk(plan.messages, 100) {
		data, err := json.Marshal(batch)
		if err != nil {
			return out, err
		}
		n, err := sqlc.New(s.Pool).DeleteDanglingMessageFiles(ctx, data)
		if err != nil {
			return out, err
		}
		out.Messages += int(n)
	}
	for _, batch := range plan.uploads {
		n, err := s.clearOrphanBatch(ctx, batch)
		if errors.Is(err, errIncompleteOwnerScan) {
			out.Incomplete += len(batch)
			continue
		}
		if err != nil {
			return out, err
		}
		out.Uploads += n
	}
	return out, ctx.Err()
}

func (s *Store) clearOrphanBatch(ctx context.Context, batch []sqlc.UploadMaintenancePageRow) (int, error) {
	tenant := batch[0].Tenant
	data, err := json.Marshal(batch)
	if err != nil {
		return 0, err
	}
	removed := 0
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		locked, err := q.LockMaintenanceUploads(ctx, sqlc.LockMaintenanceUploadsParams{Tenant: tenant, Batch: data})
		if err != nil {
			return err
		}
		ids := make([]string, len(locked))
		objects := make(map[string]string, len(locked))
		for i, r := range locked {
			ids[i] = r.ID
			objects[r.ID] = r.ObjectKey
		}
		free, err := s.withoutOwners(ctx, q, tenant, ids, objects, confirmOrphans)
		if err != nil || len(free) == 0 {
			return err
		}
		count, err := q.RemoveCleanupUploads(ctx, sqlc.RemoveCleanupUploadsParams{Tenant: tenant, Files: free})
		if err != nil {
			return err
		}
		if count != int64(len(free)) {
			return domain.ErrIndexChanged
		}
		removed = len(free)
		return nil
	})
	return removed, err
}

func (s *Store) MarkUploadsMigrated(ctx context.Context, source, target string, keys []string) (int64, error) {
	var updated int64
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for batch := range slices.Chunk(keys, 1000) {
			n, err := q.MarkUploadsMigrated(ctx, sqlc.MarkUploadsMigratedParams{Origin: source, Destination: target, Keys: batch})
			if err != nil {
				return err
			}
			updated += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}
