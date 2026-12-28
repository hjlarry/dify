package repo

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) AppMode(ctx context.Context, tenant, app string) (string, error) {
	if s.Pool == nil || uuid.Validate(tenant) != nil || uuid.Validate(app) != nil {
		return "", domain.ErrNoWorkflow
	}
	mode, err := sqlc.New(s.Pool).ExecutionAppMode(ctx, sqlc.ExecutionAppModeParams{Tenant: tenant, App: app})
	return mode, noRow(err, domain.ErrNoWorkflow)
}

func (s Runs) Logs(ctx context.Context, f domain.LogFilter) (domain.LogPage, error) {
	page := domain.LogPage{Page: f.Page, Limit: f.Limit, Data: []map[string]any{}}
	if s.Pool == nil || uuid.Validate(f.Tenant) != nil || uuid.Validate(f.App) != nil || f.Page < 1 || f.Page > 99999 || f.Limit < 1 || f.Limit > 100 {
		return page, domain.ErrNoRun
	}
	q := sqlc.New(s.Pool)
	var id, account string
	if parsed, err := uuid.Parse(f.Keyword); err == nil {
		id = parsed.String()
	}
	if f.Account != "" {
		var err error
		account, err = q.LogAccount(ctx, sqlc.LogAccountParams{Tenant: f.Tenant, Email: f.Account})
		if err != nil {
			return page, noRow(err, domain.ErrLogAccount)
		}
	}
	pattern := []rune(f.Keyword)
	rows, err := q.WorkflowLogPage(ctx, sqlc.WorkflowLogPageParams{Tenant: f.Tenant, App: f.App, Session: f.Session, Account: account, Accounts: f.Accounts, EndUsers: f.EndUsers,
		Filtered: len(f.Accounts)+len(f.EndUsers) > 0, Keyword: string(pattern[:min(len(pattern), 30)]), RunID: id, Status: f.Status, Before: timestamp(f.Before), After: timestamp(f.After),
		Detail: f.Detail, Skip: int32((f.Page - 1) * f.Limit), Size: int32(f.Limit)})
	if err != nil {
		return page, err
	}
	for _, row := range rows {
		page.Total = row.Total
		if row.LogID == "" {
			continue
		}
		page.Data = append(page.Data, map[string]any{"id": row.LogID, "workflow_run": json.RawMessage(row.Run), "created_from": row.CreatedFrom, "created_by_role": row.CreatedByRole,
			"created_by_account": json.RawMessage(row.Account), "created_by_end_user": json.RawMessage(row.EndUser), "created_at": row.CreatedAt.Time.Unix(), "details": json.RawMessage(row.Details)})
	}
	page.More = page.Total > int64(f.Limit*f.Page)
	return page, nil
}
