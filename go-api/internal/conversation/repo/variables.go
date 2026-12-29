package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func publicVariable(row sqlc.ChatVariablesRow) (domain.Variable, error) {
	var v domain.Variable
	if err := json.Unmarshal([]byte(row.Data), &v); err != nil {
		return v, err
	}
	v.ID, v.Created, v.Updated = row.ID, row.CreatedAt.Time.Unix(), row.UpdatedAt.Time.Unix()
	return v.Public()
}

func (s Store) Variables(ctx context.Context, c domain.Caller, id, filter, cursor string, limit int) ([]domain.Variable, bool, error) {
	if limit < 1 || limit > 100 {
		return nil, false, domain.ErrInvalid
	}
	if _, err := s.Conversation(ctx, c, id); err != nil {
		return nil, false, err
	}
	q := sqlc.New(s.Pool)
	p := sqlc.ChatVariablesParams{Tenant: c.Tenant, App: c.App, Conversation: id, Actor: c.User, ActorRole: c.Role, FilterName: filter, CursorID: cursor, PageSize: int32(limit + 1)}
	if cursor != "" {
		if uuid.Validate(cursor) != nil {
			return nil, false, domain.ErrVariable
		}
		stamp, err := q.ChatVariableCursor(ctx, sqlc.ChatVariableCursorParams{Tenant: c.Tenant, App: c.App, Conversation: id, Actor: c.User, ActorRole: c.Role, FilterName: filter, Variable: cursor})
		if err != nil {
			return nil, false, noRow(err, domain.ErrVariable)
		}
		p.CursorTime = stamp
	}
	rows, err := q.ChatVariables(ctx, p)
	if err != nil {
		return nil, false, err
	}
	result := make([]domain.Variable, min(len(rows), limit))
	for i := range result {
		if result[i], err = publicVariable(rows[i]); err != nil {
			return nil, false, err
		}
	}
	return result, len(rows) > limit, nil
}

func (s Store) ChangeVariable(ctx context.Context, c domain.Caller, id, variable string, value json.RawMessage) (domain.Variable, error) {
	var result domain.Variable
	if _, err := s.Conversation(ctx, c, id); err != nil {
		return result, err
	}
	if uuid.Validate(variable) != nil {
		return result, domain.ErrVariable
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		data, err := q.LockChatVariable(ctx, sqlc.LockChatVariableParams{Tenant: c.Tenant, App: c.App, Conversation: id, Actor: c.User, ActorRole: c.Role, Variable: variable})
		if err != nil {
			return noRow(err, domain.ErrVariable)
		}
		payload, err := domain.ChangeValue(data, value)
		if err != nil {
			return err
		}
		row, err := q.ChangeChatVariable(ctx, sqlc.ChangeChatVariableParams{App: c.App, Conversation: id, Variable: variable, Payload: payload})
		if err != nil {
			return noRow(err, domain.ErrVariable)
		}
		result, err = publicVariable(sqlc.ChatVariablesRow(row))
		return err
	})
	return result, err
}

func (s Store) ConsoleVariables(ctx context.Context, c domain.Caller, conversation string) ([]domain.Variable, error) {
	if !c.Valid() || c.Mode != "advanced-chat" || c.Role != "account" || c.Origin != "debugger" || uuid.Validate(conversation) != nil {
		return nil, domain.ErrInvalid
	}
	rows, err := sqlc.New(s.Pool).ConsoleChatVariables(ctx, sqlc.ConsoleChatVariablesParams{Tenant: c.Tenant, App: c.App, Conversation: conversation})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Variable, len(rows))
	for i, row := range rows {
		out[i], err = publicVariable(sqlc.ChatVariablesRow(row))
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
