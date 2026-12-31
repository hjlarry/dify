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
