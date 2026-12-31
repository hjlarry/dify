package retention

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// FreeLogs is the explicit backup-before-delete operator command. Keep
// its five independent age filters separate from scheduled retention.
type FreeLogs struct {
	Pool    *pgxpool.Pool
	Policy  commercial.HistoryPolicy
	Backups LogBackups
	Before  time.Time
	Batch   int32
	Dry     bool
}

type FreeLogResult struct {
	Matched, Related, Deleted, Files int64
	Ineligible                       bool
}

func (h FreeLogs) Tenants(ctx context.Context, after string, end time.Time) ([]string, error) {
	return sqlc.New(h.Pool).FreeLogTenants(ctx, sqlc.FreeLogTenantsParams{AfterID: after, EndAt: stamp(end)})
}

func (h FreeLogs) eligible(ctx context.Context, p sqlc.FreeLogPageParams) (bool, error) {
	kind := commercial.WorkflowHistory
	if p.Kind == "messages" || p.Kind == "conversations" {
		kind = commercial.MessageHistory
	}
	ok, err := h.Policy.Eligible(ctx, kind, []string{p.Tenant}, time.Now())
	return ok[p.Tenant], err
}

func (h FreeLogs) Clean(ctx context.Context, tenant string) (FreeLogResult, error) {
	var result FreeLogResult
	if id, err := uuid.Parse(tenant); err != nil || id.String() != tenant || h.Batch <= 0 || h.Before.IsZero() || !h.Dry && h.Backups == nil {
		return result, errors.New("invalid log backup scope")
	}
	q := sqlc.New(h.Pool)
	p := sqlc.FreeLogPageParams{Tenant: tenant, Preview: h.Dry, BatchSize: h.Batch, BeforeAt: stamp(h.Before)}
	for _, kind := range []string{"messages", "conversations", "workflow_node_executions", "workflow_runs", "workflow_app_logs"} {
		p.Kind, p.AfterID = kind, ""
		for {
			ok, err := h.eligible(ctx, p)
			if err != nil {
				return result, err
			}
			if !ok {
				result.Ineligible = true
				return result, nil
			}
			rows, err := q.FreeLogPage(ctx, p)
			if err != nil {
				return result, err
			}
			if len(rows) == 0 {
				break
			}
			ids, files, err := h.save(ctx, p, rows)
			result.Files += files
			if err != nil {
				return result, err
			}
			result.Matched += int64(len(ids))
			result.Related += int64(len(rows) - len(ids))
			if !h.Dry {
				if err = h.remove(ctx, p, rows, ids); err != nil {
					return result, err
				}
				result.Deleted += int64(len(ids))
			}
			if len(ids) < int(p.BatchSize) {
				break
			}
			p.AfterID = ids[len(ids)-1]
		}
	}
	return result, nil
}

func (h FreeLogs) save(ctx context.Context, p sqlc.FreeLogPageParams, rows []sqlc.FreeLogPageRow) ([]string, int64, error) {
	var ids []string
	var files int64
	at := time.Now()
	// The page is sorted by table name, then UUID. Retain large integers
	// and only materialize a single table's output at a time.
	for len(rows) > 0 {
		table := rows[0].TableName
		var values []json.RawMessage
		for len(rows) > 0 && rows[0].TableName == table {
			r := rows[0]
			rows = rows[1:]
			if table == p.Kind {
				ids = append(ids, r.ID)
			}
			data, err := backupRecord(table, r.Body)
			if err != nil {
				return nil, files, err
			}
			values = append(values, data)
		}
		if !h.Dry {
			if err := writeLogBackup(ctx, h.Backups, p.Tenant, table, values, at); err != nil {
				return nil, files, err
			}
			files++
		}
	}
	if len(ids) == 0 {
		return nil, files, errLogSnapshot
	}
	return ids, files, nil
}

func (h FreeLogs) remove(ctx context.Context, p sqlc.FreeLogPageParams, before []sqlc.FreeLogPageRow, ids []string) error {
	ok, err := h.eligible(ctx, p)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("workspace became ineligible during log backup")
	}
	return pgx.BeginTxFunc(ctx, h.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := q.FreeLogPage(ctx, p)
		if err != nil {
			return err
		}
		if !slices.Equal(current, before) {
			return errors.New("log records changed during backup")
		}
		var n int64
		switch p.Kind {
		case "messages":
			return purgeMessages(ctx, q, ids)
		case "conversations":
			n, err = q.RemoveFreeConversations(ctx, sqlc.RemoveFreeConversationsParams{Tenant: p.Tenant, Ids: ids})
		case "workflow_node_executions":
			n, err = q.RemoveFreeExecutions(ctx, sqlc.RemoveFreeExecutionsParams{Tenant: p.Tenant, Ids: ids})
		case "workflow_runs":
			n, err = q.RemoveFreeRuns(ctx, sqlc.RemoveFreeRunsParams{Tenant: p.Tenant, Ids: ids})
		case "workflow_app_logs":
			n, err = q.RemoveFreeAppLogs(ctx, sqlc.RemoveFreeAppLogsParams{Tenant: p.Tenant, Ids: ids})
		default:
			return errLogSnapshot
		}
		if err == nil && n != int64(len(ids)) {
			return errors.New("incomplete log removal")
		}
		return err
	})
}
