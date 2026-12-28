package repo

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func saveDraftValues(ctx context.Context, q *sqlc.Queries, p domain.Principal, values []domain.DraftValue) error {
	if len(values) == 0 {
		return nil
	}
	if p.Role != "account" || !p.Valid() {
		return domain.ErrRunConflict
	}
	items, err := json.Marshal(values)
	if err != nil {
		return err
	}
	count, err := q.SaveDebugValues(ctx, sqlc.SaveDebugValuesParams{Tenant: p.Tenant, App: p.App, Actor: p.User, Items: string(items)})
	if err != nil {
		return err
	}
	for _, v := range values {
		if !v.Initial {
			count--
		}
	}
	if count < 0 {
		return domain.ErrRunConflict
	}
	return nil
}

func (s Runs) DraftValues(ctx context.Context, p domain.Principal, nodes []string) ([]domain.DraftValue, error) {
	values, _, err := s.debugValues(ctx, p, sqlc.ReadDebugValuesParams{Nodes: nodes})
	return values, err
}
func (s Runs) DraftPage(ctx context.Context, p domain.Principal, page, limit int) ([]domain.DraftValue, int64, error) {
	if page < 1 || page > 100000 || limit < 1 || limit > 100 {
		return nil, 0, domain.ErrNoDraftValue
	}
	return s.debugValues(ctx, p, sqlc.ReadDebugValuesParams{Summary: true, PageSize: int32(limit), SkipRows: int32((page - 1) * limit)})
}
func (s Runs) DraftValue(ctx context.Context, p domain.Principal, id string) (domain.DraftValue, error) {
	if uuid.Validate(id) != nil {
		return domain.DraftValue{}, domain.ErrNoDraftValue
	}
	values, _, err := s.debugValues(ctx, p, sqlc.ReadDebugValuesParams{ID: id})
	if err != nil {
		return domain.DraftValue{}, err
	}
	if len(values) != 1 {
		return domain.DraftValue{}, domain.ErrNoDraftValue
	}
	return values[0], nil
}
func (s Runs) debugValues(ctx context.Context, p domain.Principal, param sqlc.ReadDebugValuesParams) ([]domain.DraftValue, int64, error) {
	if s.Pool == nil || p.Role != "account" || !p.Valid() {
		return nil, 0, domain.ErrNoWorkflow
	}
	param.Tenant, param.App, param.Actor = p.Tenant, p.App, p.User
	rows, err := sqlc.New(s.Pool).ReadDebugValues(ctx, param)
	if err != nil {
		return nil, 0, err
	}
	values := make([]domain.DraftValue, len(rows))
	var count int64
	for i, r := range rows {
		count = r.Total
		values[i] = domain.DraftValue{ID: r.ID, Node: r.NodeID, Name: r.Name, Description: r.Description, Kind: r.ValueType, Body: r.Body, Visible: r.Visible, Editable: r.Editable, Execution: r.Execution, Initial: r.IsDefaultValue, Upload: r.UploadID, OriginalKind: r.OriginalKind, Created: r.CreatedAt.Time, Updated: r.UpdatedAt.Time, Edited: r.LastEditedAt.Time,
			Truncated: r.Truncated, Size: r.OriginalSize, Length: r.OriginalLength}
	}
	return values, count, nil
}

func (s Runs) DebugResult(ctx context.Context, p domain.Principal, workflow, node, id string) (json.RawMessage, error) {
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(workflow) != nil || node == "" || id != "" && uuid.Validate(id) != nil {
		return nil, domain.ErrNoRun
	}
	rows, err := sqlc.New(s.Pool).NodeExecutionDetails(ctx, sqlc.NodeExecutionDetailsParams{Tenant: p.Tenant, App: p.App, Workflow: workflow, Node: node, ID: id})
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, domain.ErrNoRun
	}
	return rows[0].Detail, nil
}

func (s Runs) StepConversation(ctx context.Context, p domain.Principal, preferred string) (string, error) {
	if s.Pool == nil || !p.Valid() || p.Role != "account" {
		return "", domain.ErrNoWorkflow
	}
	var id string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockExecutionApp(ctx, sqlc.LockExecutionAppParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.Role}); err != nil {
			return err
		}
		var err error
		id, err = q.FindDebugConversation(ctx, sqlc.FindDebugConversationParams{Tenant: p.Tenant, App: p.App, Actor: p.User, Preferred: preferred})
		if errors.Is(err, pgx.ErrNoRows) {
			id, err = q.CreateDebugConversation(ctx, sqlc.CreateDebugConversationParams{Tenant: p.Tenant, App: p.App, Actor: p.User})
		}
		return err
	})
	return id, err
}
