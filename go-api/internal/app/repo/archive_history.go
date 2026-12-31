package repo

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ArchiveCandidates(ctx context.Context, w archive.Window, tenants, prefixes []string, after archive.Run, limit int32) ([]archive.Run, error) {
	if !w.Valid() || limit <= 0 || len(tenants) > 0 && len(prefixes) > 0 {
		return nil, archive.ErrScope
	}
	if after.ID == "" {
		after.ID = uuid.Nil.String()
	}
	rows, err := sqlc.New(s.Pool).ArchiveCandidates(ctx, sqlc.ArchiveCandidatesParams{StartAt: exportStamp(&w.Start), BeforeAt: exportStamp(&w.End),
		Tenants: tenants, Prefixes: prefixes, Shards: int32(w.Shards), Shard: int32(w.Shard), CursorAt: exportStamp(&after.Created), CursorID: after.ID, Batch: limit})
	if err != nil {
		return nil, err
	}
	result := make([]archive.Run, len(rows))
	for i, r := range rows {
		result[i] = archive.Run{Tenant: r.Tenant, ID: r.ID, Created: r.CreatedAt.Time}
	}
	return result, nil
}

func archiveIDs(rows []archive.Record) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.String("id")
	}
	return ids
}

func historyRows(ctx context.Context, q *sqlc.Queries, ids []string, prior archive.Snapshot) (archive.Snapshot, error) {
	rows, err := q.ArchiveHistoryRows(ctx, sqlc.ArchiveHistoryRowsParams{
		Runs: ids, Logs: archiveIDs(prior["workflow_app_logs"]), Nodes: archiveIDs(prior["workflow_node_executions"]),
		Offloads: archiveIDs(prior["workflow_node_execution_offload"]), Pauses: archiveIDs(prior["workflow_pauses"]),
		Reasons: archiveIDs(prior["workflow_pause_reasons"]), Triggers: archiveIDs(prior["workflow_trigger_logs"]),
	})
	if err != nil {
		return nil, err
	}
	s := archive.Snapshot{}
	for _, name := range archive.TableNames() {
		s[name] = nil
	}
	for _, row := range rows {
		record, err := archive.DecodeRecord(row.TableName, row.Body)
		if err != nil {
			return nil, err
		}
		s[row.TableName] = append(s[row.TableName], record)
	}
	return s, nil
}

// Take a consistent snapshot in one SELECT. Keep object I/O outside the
// transaction. A later source purge must compare the full live content.
func (s *Store) ArchiveSnapshot(ctx context.Context, b archive.Batch) (archive.Snapshot, error) {
	ids := b.IDs()
	data, err := historyRows(ctx, sqlc.New(s.Pool), ids, nil)
	if err != nil {
		return nil, err
	}
	if err = data.Validate(b.WorkspaceMonth, ids); err != nil {
		return nil, err
	}
	for name, records := range data {
		slices.SortFunc(records, func(a, b archive.Record) int {
			if name == "workflow_runs" {
				if diff := a["created_at"].(time.Time).Compare(b["created_at"].(time.Time)); diff != 0 {
					return diff
				}
			}
			return strings.Compare(a.String("id"), b.String("id"))
		})
	}
	for i, row := range data["workflow_runs"] {
		if row.String("id") != ids[i] || !row["created_at"].(time.Time).Equal(b.Runs[i].Created) {
			return nil, archive.ErrDrift
		}
	}
	return data, nil
}

func (s *Store) RegisterArchive(ctx context.Context, row archive.Stored) error {
	if uuid.Validate(row.Tenant) != nil || !row.Period.Valid() || row.Runs < 1 || row.Runs > 1<<31-1 || row.Runs != int64(len(row.IDs)) ||
		row.Rows < row.Runs || row.Bytes < 1 || row.ArchivedAt.IsZero() || row.Deletion != "" ||
		row.Ref.Bundle != archive.BundleID(row.IDs) || !row.Window.Valid() || row.Shard != row.Window.ShardName() {
		return archive.ErrScope
	}
	n, err := sqlc.New(s.Pool).RegisterHistoryArchive(ctx, sqlc.RegisterHistoryArchiveParams{
		Tenant: row.Tenant, ArchiveYear: int32(row.Year), ArchiveMonth: int32(row.Month), Shard: row.Shard, Bundle: row.Ref.Bundle,
		Runs: int32(row.Runs), Rows: row.Rows, Bytes: row.Bytes, ArchivedAt: exportStamp(&row.ArchivedAt)})
	if err == nil && n != 1 {
		return archive.ErrDrift
	}
	return err
}

func (s *Store) HistoryPage(ctx context.Context, p archive.Page) ([]archive.CatalogEntry, error) {
	if !p.Valid() || p.Limit <= 0 {
		return nil, archive.ErrScope
	}
	q := sqlc.New(s.Pool)
	if p.After != "" {
		if uuid.Validate(p.After) != nil {
			return nil, archive.ErrScope
		}
		outside, err := q.HistoryCursorOutsideScope(ctx, sqlc.HistoryCursorOutsideScopeParams{CursorID: p.After, ArchiveYear: int32(p.Year), ArchiveMonth: int32(p.Month), Tenants: p.Tenants, Shard: p.Shard})
		if err != nil {
			return nil, err
		}
		if outside {
			return nil, archive.ErrScope
		}
	}
	rows, err := q.HistoryArchivePage(ctx, sqlc.HistoryArchivePageParams{CursorID: p.After, ArchiveYear: int32(p.Year), ArchiveMonth: int32(p.Month), Tenants: p.Tenants, Shard: p.Shard, Batch: p.Limit})
	if err != nil {
		return nil, err
	}
	result := make([]archive.CatalogEntry, len(rows))
	for i, r := range rows {
		result[i] = archive.CatalogEntry{Tenant: r.Tenant, Bundle: archive.Bundle{Period: p.Period, Ref: archive.Ref{Shard: r.Shard, Bundle: r.BundleID}, CatalogID: r.ID,
			Runs: int64(r.WorkflowRunCount), Rows: r.RowCount, Bytes: r.ArchiveBytes, ArchivedAt: r.ArchivedAt.Time}}
	}
	return result, nil
}

func (s *Store) ArchiveCounts(ctx context.Context, w archive.Window) ([]archive.SourceCount, error) {
	if !w.Valid() || w.Shards != 1 {
		return nil, archive.ErrScope
	}
	rows, err := sqlc.New(s.Pool).PlanHistoryArchive(ctx, sqlc.PlanHistoryArchiveParams{StartAt: exportStamp(&w.Start), BeforeAt: exportStamp(&w.End)})
	if err != nil {
		return nil, err
	}
	out := make([]archive.SourceCount, len(rows))
	for i, r := range rows {
		out[i] = archive.SourceCount{Tenant: r.Tenant, Runs: r.Runs, Nodes: r.Nodes}
	}
	return out, nil
}
