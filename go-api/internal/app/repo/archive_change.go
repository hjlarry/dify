package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func lockHistory(ctx context.Context, q *sqlc.Queries, c archive.Change) error {
	_, err := q.LockHistoryBundle(ctx, sqlc.LockHistoryBundleParams{
		Catalog: c.CatalogID, Tenant: c.Tenant, ArchiveYear: int32(c.Year), ArchiveMonth: int32(c.Month), Shard: c.Shard, Bundle: c.Ref.Bundle,
		Runs: int32(c.Runs), Rows: c.Rows, Bytes: c.Bytes, ArchivedAt: exportStamp(&c.ArchivedAt)})
	if errors.Is(err, pgx.ErrNoRows) {
		return archive.ErrDrift
	}
	if err != nil {
		return err
	}
	return guardHistory(ctx, q, c.Tenant, c.IDs, c.Data)
}

func guardHistory(ctx context.Context, q *sqlc.Queries, tenant string, ids []string, data archive.Snapshot) error {
	owners := make([]map[string]string, 0, len(ids))
	var apps []string
	for _, r := range data["workflow_runs"] {
		owners = append(owners, map[string]string{"id": r.String("id"), "app_id": r.String("app_id")})
		apps = append(apps, r.String("app_id"))
	}
	for _, r := range data["workflow_node_executions"] {
		apps = append(apps, r.String("app_id"))
	}
	slices.Sort(apps)
	body, err := json.Marshal(owners)
	if err != nil {
		return err
	}
	blocked, err := q.HistoryBlocked(ctx, sqlc.HistoryBlockedParams{Tenant: tenant, Ids: ids, Apps: slices.Compact(apps), Owners: body})
	if err != nil {
		return err
	}
	if blocked {
		return archive.ErrTransition
	}
	return nil
}

func deleteHistory(ctx context.Context, q *sqlc.Queries, tenant string, ids []string, live archive.Snapshot) error {
	// Only IDs from the fully compared live snapshot reach these queries.
	remove := map[string]func(context.Context, []string) (int64, error){
		"workflow_runs":                   q.RemoveArchivedRuns,
		"workflow_app_logs":               q.RemoveArchivedAppLogs,
		"workflow_node_executions":        q.RemoveArchivedNodes,
		"workflow_node_execution_offload": q.RemoveArchivedOffloads,
		"workflow_pauses":                 q.RemoveArchivedPauses,
		"workflow_pause_reasons":          q.RemoveArchivedPauseReasons,
		"workflow_trigger_logs":           q.RemoveArchivedTriggerLogs,
	}
	if err := q.RemoveArchivedJobs(ctx, sqlc.RemoveArchivedJobsParams{Ids: ids, Tenant: tenant}); err != nil {
		return err
	}
	for _, table := range slices.Backward(archive.TableNames()) {
		rows := live[table]
		if len(rows) == 0 {
			continue
		}
		n, err := remove[table](ctx, archiveIDs(rows))
		if err != nil {
			return err
		}
		if n != int64(len(rows)) {
			return archive.ErrDrift
		}
	}
	return nil
}

func restoreHistory(ctx context.Context, q *sqlc.Queries, data archive.Snapshot) error {
	insert := map[string]func(context.Context, []byte) (int64, error){
		"workflow_runs":                   q.RestoreArchivedRuns,
		"workflow_app_logs":               q.RestoreArchivedAppLogs,
		"workflow_node_executions":        q.RestoreArchivedNodes,
		"workflow_node_execution_offload": q.RestoreArchivedOffloads,
		"workflow_pauses":                 q.RestoreArchivedPauses,
		"workflow_pause_reasons":          q.RestoreArchivedPauseReasons,
		"workflow_trigger_logs":           q.RestoreArchivedTriggerLogs,
	}
	for _, table := range archive.TableNames() {
		for rows := range slices.Chunk(data[table], 500) {
			body, err := json.Marshal(rows)
			if err != nil {
				return err
			}
			n, err := insert[table](ctx, body)
			if err != nil {
				return err
			}
			if n != int64(len(rows)) {
				return archive.ErrDrift
			}
		}
	}
	return nil
}

// ChangeHistory checks the catalog, live payloads and work ownership in
// one transaction. Only the durable intent marker precedes the SQL changes.
func (s *Store) ChangeHistory(ctx context.Context, c archive.Change, start func(context.Context) error, renew func() bool) (archive.Action, error) {
	if err := c.Validate(); err != nil {
		return archive.NoChange, err
	}
	var action archive.Action
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockHistory(ctx, q, c); err != nil {
			return err
		}
		live, err := historyRows(ctx, q, c.IDs, c.Data)
		if err != nil {
			return err
		}
		action, err = c.Marks.Decide(c.Restore, c.Data, live)
		if err != nil || c.Dry || action == archive.NoChange {
			return err
		}
		if !renew() {
			return archive.ErrTransition
		}
		if action == archive.FinishMarkers {
			return nil
		}
		if err = start(ctx); err != nil {
			return err
		}
		if c.Restore {
			err = restoreHistory(ctx, q, c.Data)
		} else {
			err = deleteHistory(ctx, q, c.Tenant, c.IDs, live)
		}
		if err != nil {
			return err
		}
		after, err := historyRows(ctx, q, c.IDs, c.Data)
		if err != nil {
			return err
		}
		if c.Restore {
			if err = c.Data.CheckLive(after, true); err != nil {
				return err
			}
		} else if !after.Empty() {
			return archive.ErrDrift
		}
		if !renew() {
			return archive.ErrTransition
		}
		return nil
	})
	if err != nil {
		return archive.NoChange, err
	}
	return action, nil
}

// Exclude the resume cursor from preflight. A mixed month cannot be
// split safely even if the first part of it has already been processed.
func (s *Store) CheckHistoryShards(ctx context.Context, p archive.Page, total int) error {
	if total < 1 || total > 16 || !p.Valid() {
		return archive.ErrScope
	}
	expected := make([]string, total)
	for i := range expected {
		expected[i] = archive.Window{Shard: i, Shards: total}.ShardName()
	}
	if !slices.Contains(expected, p.Shard) {
		return archive.ErrScope
	}
	invalid, err := sqlc.New(s.Pool).MismatchedHistoryShards(ctx, sqlc.MismatchedHistoryShardsParams{ArchiveYear: int32(p.Year), ArchiveMonth: int32(p.Month), Tenants: p.Tenants, Expected: expected})
	if err != nil {
		return err
	}
	if invalid {
		return archive.ErrScope
	}
	return nil
}
