package repo

import (
	"bufio"
	"context"
	_ "embed"
	"io"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Keep the projection separate so pgx can stream the matching IDs without
// allocating a slice proportional to the size of the entire export.
//
//go:embed log_agent_selection.sql
var agentExportSelection string

func agentSelectionArgs(sc domain.Scope, f domain.LogSelection) pgx.StrictNamedArgs {
	var invokes []string
	for _, s := range f.Scopes {
		switch s {
		case "service-api", "explore", "web-app", "debugger", "openapi", "trigger":
			invokes = append(invokes, s)
		}
	}
	return pgx.StrictNamedArgs{
		"tenant": sc.Tenant, "app": sc.App, "agent": sc.Agent, "scopes": f.Scopes, "callers": f.Callers, "invokes": invokes,
		"filtered": len(f.Users)+len(f.Accounts) > 0, "users": f.Users, "accounts": f.Accounts,
		"start_at": pgtype.Timestamp{Time: f.Dates.Start, Valid: !f.Dates.Start.IsZero()},
		"end_at":   pgtype.Timestamp{Time: f.Dates.End, Valid: !f.Dates.End.IsZero()},
	}
}

func (s *Store) AgentPreview(ctx context.Context, sc domain.Scope, f domain.LogSelection) (*domain.ExportCounts, error) {
	return exportRead(ctx, true, func(ctx context.Context) (*domain.ExportCounts, error) {
		var counts domain.ExportCounts
		err := s.Pool.QueryRow(ctx, agentExportSelection+`
 SELECT count(DISTINCT (workflow,log_id)),count(*) FROM selected`, agentSelectionArgs(sc, f)).Scan(&counts.Logs, &counts.Rows)
		return &counts, err
	})

}

// Capture IDs in one statement. This fixes membership and ordering without
// keeping a database snapshot open while responses are decoded or uploaded.
func (s *Store) AgentExport(ctx context.Context, sc domain.Scope, f domain.LogSelection, visit domain.ExportVisitor) error {
	ids, err := os.CreateTemp("", "dify-log-ids-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(ids.Name()) }()
	defer func() { _ = ids.Close() }()
	remaining, err := exportRead(ctx, false, func(ctx context.Context) (int64, error) {
		if err := ids.Truncate(0); err != nil {
			return 0, err
		}
		if _, err := ids.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		rows, err := s.Pool.Query(ctx, agentExportSelection+`
 SELECT (CASE WHEN workflow THEN 'n' ELSE 'm' END)||row_id::text FROM selected
 ORDER BY created_at,workflow,row_id`, agentSelectionArgs(sc, f))
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		writer := bufio.NewWriter(ids)
		var num int64
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return 0, err
			}
			if _, err = writer.WriteString(id + "\n"); err != nil {
				return 0, err
			}
			num++
		}
		if err = rows.Err(); err != nil {
			return 0, err
		}
		return num, writer.Flush()
	})
	if err != nil {
		return err
	}
	if _, err = ids.Seek(0, io.SeekStart); err != nil {
		return err
	}
	scanner := bufio.NewScanner(ids)
	q := sqlc.New(s.Pool)
	batch := make([]string, 0, 100)
	for scanner.Scan() {
		key := scanner.Text()
		remaining--
		if len(key) != 37 || key[0] != 'm' && key[0] != 'n' {
			return domain.ErrExportUnavailable
		}
		batch = append(batch, key)
		if len(batch) == cap(batch) {
			if err = agentPayloads(ctx, q, sc, batch, visit); err != nil {
				return err
			}
			batch = batch[:0]
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	if remaining != 0 {
		return io.ErrUnexpectedEOF
	}
	if len(batch) > 0 {
		return agentPayloads(ctx, q, sc, batch, visit)
	}
	return nil
}

func agentPayloads(ctx context.Context, q *sqlc.Queries, sc domain.Scope, batch []string, visit domain.ExportVisitor) error {
	p := sqlc.ExportAgentRowsParams{Agent: sc.Agent, Tenant: sc.Tenant, App: sc.App}
	for _, key := range batch {
		if key[0] == 'm' {
			p.WebIds = append(p.WebIds, key[1:])
		} else {
			p.NodeIds = append(p.NodeIds, key[1:])
		}
	}
	rows, err := exportRead(ctx, false, func(ctx context.Context) ([]sqlc.ExportAgentRowsRow, error) { return q.ExportAgentRows(ctx, p) })
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return domain.ErrAgentMissing
	}
	payloads := make(map[string]domain.LogRow, len(rows))
	for _, row := range rows {
		if row.MessageID == "" {
			continue
		}
		key := "m" + row.MessageID
		r := domain.LogRow{Source: "WebApp", Created: row.CreatedAt.Time, Conversation: row.ConversationID, Message: row.MessageID,
			User: row.UserID, Account: row.AccountID, Input: row.Question, Response: row.Answer, Rating: row.Rating, Feedback: row.Feedback, Status: row.State}
		if row.Workflow {
			key = "n" + row.MessageID
			r.Source = "Workflow"
			r.Input, r.Response = domain.AgentNodeExchange(row.Title, row.Question, row.Answer)
		}
		payloads[key] = r
	}
	for _, key := range batch {
		if row, ok := payloads[key]; ok {
			if err = visit(row); err != nil {
				return err
			}
		}
	}
	return nil
}
