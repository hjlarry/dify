package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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
	return readDebugValues(ctx, sqlc.New(s.Pool), p, param)
}
func readDebugValues(ctx context.Context, q *sqlc.Queries, p domain.Principal, param sqlc.ReadDebugValuesParams) ([]domain.DraftValue, int64, error) {
	param.Tenant, param.App, param.Actor = p.Tenant, p.App, p.User
	rows, err := q.ReadDebugValues(ctx, param)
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

func (s Runs) EditValue(ctx context.Context, p domain.Principal, before, after domain.DraftValue, reset *domain.Version, replace bool, uploads []string) (domain.DraftValue, error) {
	var result domain.DraftValue
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(before.ID) != nil || before.ID != after.ID || before.Node != after.Node || !json.Valid([]byte(after.Body)) {
		return result, domain.ErrNoDraftValue
	}
	param := sqlc.EditDebugValueParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ID: before.ID, Updated: timestamp(before.Updated), Previous: before.Kind,
		Name: after.Name, Kind: after.Kind, Body: after.Body, ReplaceValue: replace}
	if reset != nil {
		param.Workflow, param.Graph, param.Variables, param.Reset = reset.ID, reset.Graph, reset.Conversation, true
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if len(uploads) > 0 {
			ids, err := q.LockDebugUploads(ctx, sqlc.LockDebugUploadsParams{Tenant: p.Tenant, Files: uploads})
			if err != nil {
				return err
			}
			if len(ids) != len(uploads) {
				return domain.ErrDraftConflict
			}
		}
		n, err := q.EditDebugValue(ctx, param)
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.Code == "23505" {
			return domain.ErrDraftConflict
		}
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDraftConflict
		}
		rows, _, err := readDebugValues(ctx, q, p, sqlc.ReadDebugValuesParams{ID: before.ID})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return domain.ErrNoDraftValue
		}
		result = rows[0]
		return nil
	})
	return result, err
}

func (s Runs) DeleteValues(ctx context.Context, p domain.Principal, id, node string, updated time.Time) error {
	if s.Pool == nil || !p.Valid() || p.Role != "account" || id != "" && uuid.Validate(id) != nil {
		return domain.ErrNoDraftValue
	}
	n, err := sqlc.New(s.Pool).DeleteDebugValues(ctx, sqlc.DeleteDebugValuesParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ID: id, Node: node, Updated: timestamp(updated)})
	if err == nil && id != "" && n == 0 {
		if !updated.IsZero() {
			return domain.ErrDraftConflict
		}
		return domain.ErrNoDraftValue
	}
	return err
}

func (s Runs) OriginalValue(ctx context.Context, p domain.Principal, v domain.DraftValue) (string, string, error) {
	if !p.Valid() || p.Role != "account" || s.Pool == nil {
		return "", "", domain.ErrNoDraftValue
	}
	if v.Execution == "" {
		return "", "", nil
	}
	name := v.Name
	if v.Node == "sys" {
		name = "sys." + name
	}
	row, err := sqlc.New(s.Pool).OriginalDebugValue(ctx, sqlc.OriginalDebugValueParams{Tenant: p.Tenant, App: p.App, Actor: p.User, Execution: v.Execution, OutputName: name, System: v.Node == "sys"})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return row.Original, row.UploadID, err
}

func (s Runs) SaveFormPreview(ctx context.Context, p domain.Principal, v domain.Version, values []domain.DraftValue) error {
	return s.withFormDraft(ctx, p, v, func(q *sqlc.Queries) error { return saveDraftValues(ctx, q, p, values) })
}

// Delivery tests have no workflow run, pause, or worker mail to enqueue.
func (s Runs) SaveTestForm(ctx context.Context, p domain.Principal, v domain.Version, f domain.FormRecord, d domain.Delivery) error {
	if f.Tenant != p.Tenant || f.App != p.App || f.Run != "" || f.Conversation != "" || d.Kind != "email" || len(d.Recipients) == 0 {
		return domain.ErrFormData
	}
	return s.withFormDraft(ctx, p, v, func(q *sqlc.Queries) error { return addForm(ctx, q, f, []domain.Delivery{d}) })
}

func (s Runs) withFormDraft(ctx context.Context, p domain.Principal, v domain.Version, write func(*sqlc.Queries) error) error {
	if !p.Valid() || p.Role != "account" || v.Version != "draft" {
		return domain.ErrNoWorkflow
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := definition(ctx, q, domain.Target{Principal: p, Draft: true})
		if err != nil {
			return err
		}
		if current != v {
			return domain.ErrDraftConflict
		}
		return write(q)
	})
}
