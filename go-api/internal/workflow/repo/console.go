package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) RunPage(ctx context.Context, f domain.RunFilter) ([]json.RawMessage, bool, error) {
	if s.Pool == nil || !f.Valid() || f.Role != "account" || f.Limit < 1 || f.Limit > 100 {
		return nil, false, domain.ErrNoRun
	}
	q := sqlc.New(s.Pool)
	param := sqlc.ConsoleRunPageParams{Tenant: f.Tenant, App: f.App, Chat: f.Chat, Origin: f.Origin, Status: f.Status, PageSize: int32(f.Limit + 1), LastID: f.Last}
	if f.Last != "" {
		if uuid.Validate(f.Last) != nil {
			return nil, false, domain.ErrRunCursor
		}
		cursor, err := q.ConsoleRunCursor(ctx, sqlc.ConsoleRunCursorParams{Tenant: f.Tenant, App: f.App, Origin: f.Origin, Status: f.Status, LastID: f.Last})
		if err != nil {
			return nil, false, noRow(err, domain.ErrRunCursor)
		}
		param.Before = cursor
	}
	rows, err := q.ConsoleRunPage(ctx, param)
	if err != nil {
		return nil, false, err
	}
	page := make([]json.RawMessage, min(len(rows), f.Limit))
	for i := range page {
		page[i] = rows[i]
	}
	return page, len(rows) > f.Limit, nil
}
func (s Runs) RunCounts(ctx context.Context, f domain.RunFilter) (map[string]int64, error) {
	if s.Pool == nil || !f.Valid() || f.Role != "account" {
		return nil, domain.ErrNoRun
	}
	rows, err := sqlc.New(s.Pool).ConsoleRunCounts(ctx, sqlc.ConsoleRunCountsParams{Tenant: f.Tenant, App: f.App, Origin: f.Origin, Status: f.Status, After: timestamp(f.After)})
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{"total": 0, "running": 0, "succeeded": 0, "failed": 0, "stopped": 0, "partial_succeeded": 0}
	for _, r := range rows {
		counts["total"] += r.Quantity
		k := r.Status
		if k == "partial-succeeded" {
			k = "partial_succeeded"
		}
		if _, ok := counts[k]; ok && k != "total" {
			counts[k] = r.Quantity
		}
	}
	return counts, nil
}

func (s Runs) RunDetail(ctx context.Context, p domain.Principal, id string) (json.RawMessage, error) {
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(id) != nil {
		return nil, domain.ErrNoRun
	}
	raw, err := sqlc.New(s.Pool).ConsoleRunDetail(ctx, sqlc.ConsoleRunDetailParams{Tenant: p.Tenant, App: p.App, RunID: id})
	return raw, noRow(err, domain.ErrNoRun)
}

func (s Runs) NodeTraces(ctx context.Context, p domain.Principal, run, parent string) ([]domain.NodeTrace, error) {
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(run) != nil {
		return nil, domain.ErrNoRun
	}
	q := sqlc.New(s.Pool)
	if _, err := q.AppRunOwner(ctx, sqlc.AppRunOwnerParams{Tenant: p.Tenant, App: p.App, RunID: run}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) && parent == "" {
			return []domain.NodeTrace{}, nil
		}
		return nil, noRow(err, domain.ErrNoRun)
	}
	rows, err := q.NodeExecutionDetails(ctx, sqlc.NodeExecutionDetailsParams{Tenant: p.Tenant, App: p.App, RunID: run, ParentID: parent})
	if err != nil {
		return nil, err
	}
	traces := make([]domain.NodeTrace, len(rows))
	for i, r := range rows {
		var obj map[string]any
		d := json.NewDecoder(bytes.NewReader(r.Detail))
		d.UseNumber()
		if err := d.Decode(&obj); err != nil {
			return nil, err
		}
		traces[i] = domain.NodeTrace{App: r.SourceApp, Execution: r.Execution, Data: obj}
	}
	return traces, nil
}

func (s Runs) PauseDetails(ctx context.Context, tenant, id string) (domain.PauseDetails, error) {
	var result domain.PauseDetails
	if s.Pool == nil || uuid.Validate(tenant) != nil || uuid.Validate(id) != nil {
		return result, domain.ErrNoRun
	}
	rows, err := sqlc.New(s.Pool).ConsoleRunPauses(ctx, sqlc.ConsoleRunPausesParams{Tenant: tenant, RunID: id})
	if err != nil {
		return result, err
	}
	if len(rows) == 0 {
		return result, domain.ErrNoRun
	}
	result.At = rows[0].PausedAt.Time
	for _, r := range rows {
		if r.FormID != "" {
			result.Forms = append(result.Forms, domain.PauseForm{ID: r.FormID, Node: r.Node, Title: r.Title, Token: r.Token})
		}
	}
	return result, nil
}
