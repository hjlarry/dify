package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ArchiveIndex(ctx context.Context, tenant string, p archive.Period) ([]archive.Bundle, error) {
	rows, err := sqlc.New(s.Pool).WorkflowArchiveIndex(ctx, sqlc.WorkflowArchiveIndexParams{Tenant: tenant, ArchiveYear: int32(p.Year), ArchiveMonth: int32(p.Month)})
	if err != nil {
		return nil, err
	}
	result := make([]archive.Bundle, len(rows))
	for i, r := range rows {
		result[i] = archive.Bundle{
			Period: archive.Period{Year: int(r.Year), Month: int(r.Month)}, Ref: archive.Ref{Shard: r.Shard, Bundle: r.BundleID}, CatalogID: r.ID,
			Runs: int64(r.WorkflowRunCount), Rows: r.RowCount, Bytes: r.ArchiveBytes, ArchivedAt: r.ArchivedAt.Time, Deletion: r.DeletionStatus,
		}
	}
	return result, nil
}

func (s *Store) RequestArchiveDeletion(ctx context.Context, m archive.WorkspaceMonth) (string, error) {
	statuses, err := sqlc.New(s.Pool).RequestArchiveDeletion(ctx, sqlc.RequestArchiveDeletionParams{Tenant: m.Tenant, ArchiveYear: int32(m.Year), ArchiveMonth: int32(m.Month)})
	if err != nil {
		return "", err
	}
	if len(statuses) == 0 {
		return archive.Completed, nil
	}
	for _, status := range statuses {
		if status == archive.Processing {
			return status, nil
		}
	}
	return archive.Pending, nil
}

func (s *Store) PendingArchiveDeletions(ctx context.Context) ([]archive.WorkspaceMonth, error) {
	rows, err := sqlc.New(s.Pool).PendingArchiveDeletions(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]archive.WorkspaceMonth, len(rows))
	for i, r := range rows {
		result[i] = archive.WorkspaceMonth{Tenant: r.Tenant, Period: archive.Period{Year: int(r.Year), Month: int(r.Month)}}
	}
	return result, nil
}

// The caller holds the month lease. Processing rows from a crashed attempt
// remain eligible. A concurrent request can only add work to the next pass.
func (s *Store) ClaimArchiveDeletion(ctx context.Context, m archive.WorkspaceMonth) ([]archive.Bundle, error) {
	rows, err := sqlc.New(s.Pool).ClaimArchiveDeletion(ctx, sqlc.ClaimArchiveDeletionParams{Tenant: m.Tenant, ArchiveYear: int32(m.Year), ArchiveMonth: int32(m.Month)})
	if err != nil {
		return nil, err
	}
	result := make([]archive.Bundle, len(rows))
	for i, r := range rows {
		result[i] = archive.Bundle{Period: m.Period, Ref: archive.Ref{Shard: r.Shard, Bundle: r.BundleID}, CatalogID: r.ID, Deletion: archive.Processing}
	}
	return result, nil
}

func (s *Store) FinishArchiveDeletion(ctx context.Context, m archive.WorkspaceMonth, rows []archive.Bundle, success bool) error {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.CatalogID
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		args := sqlc.DeleteArchiveCatalogParams{Tenant: m.Tenant, ArchiveYear: int32(m.Year), ArchiveMonth: int32(m.Month), CatalogIds: ids}
		var count int64
		var err error
		if success {
			count, err = q.DeleteArchiveCatalog(ctx, args)
		} else {
			count, err = q.FailArchiveDeletion(ctx, sqlc.FailArchiveDeletionParams(args))
		}
		if err == nil && count != int64(len(ids)) {
			return errors.New("archive deletion claim changed")
		}
		return err
	})
}
