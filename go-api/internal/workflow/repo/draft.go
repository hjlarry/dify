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
	if s.Pool == nil || p.Role != "account" || !p.Valid() {
		return nil, domain.ErrNoWorkflow
	}
	rows, err := sqlc.New(s.Pool).ReadDebugValues(ctx, sqlc.ReadDebugValuesParams{Tenant: p.Tenant, App: p.App, Actor: p.User, Nodes: nodes})
	if err != nil {
		return nil, err
	}
	values := make([]domain.DraftValue, len(rows))
	for i, r := range rows {
		values[i] = domain.DraftValue{ID: r.ID, Node: r.NodeID, Name: r.Name, Description: r.Description, Kind: r.ValueType, Body: r.Value, Visible: r.Visible, Editable: r.Editable, Execution: r.Execution, Initial: r.IsDefaultValue, Upload: r.UploadID, OriginalKind: r.OriginalKind, Created: r.CreatedAt.Time, Updated: r.UpdatedAt.Time, Edited: r.LastEditedAt.Time}
	}
	return values, nil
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
