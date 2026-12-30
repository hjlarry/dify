package repo

import (
	"context"
	_ "embed"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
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
	rows, err := exportRead(ctx, true, func(ctx context.Context) ([]domain.ExportCounts, error) {
		var counts domain.ExportCounts
		err := s.Pool.QueryRow(ctx, agentExportSelection+`
 SELECT count(DISTINCT (workflow,log_id)),count(*) FROM selected`, agentSelectionArgs(sc, f)).Scan(&counts.Logs, &counts.Rows)
		return []domain.ExportCounts{counts}, err
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}
