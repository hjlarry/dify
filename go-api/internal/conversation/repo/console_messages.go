package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type ConsoleMessage struct {
	Message
	Record    sqlc.ConsoleMessageRowsRow
	Feedbacks []sqlc.ConsoleMessageFeedbackRow
}

func (s Store) MessageAgent(ctx context.Context, c domain.Caller) (string, error) {
	if !c.Valid() || c.Mode != "agent" || c.Role != "account" {
		return "", domain.ErrMessage
	}
	agent, err := sqlc.New(s.Pool).MessageAgentBinding(ctx, sqlc.MessageAgentBindingParams{Tenant: c.Tenant, App: c.App})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return agent, err
}

func (s Store) ConsoleMessages(ctx context.Context, c domain.Caller, conversation, cursor, single string, owner bool, limit int) ([]ConsoleMessage, bool, error) {
	if !c.Principal.Valid() || c.Role != "account" || c.Origin != "debugger" || limit < 1 || limit > 100 {
		return nil, false, domain.ErrInvalid
	}
	if single != "" {
		if uuid.Validate(single) != nil {
			return nil, false, domain.ErrMessage
		}
	} else if !c.Valid() || uuid.Validate(conversation) != nil || cursor != "" && uuid.Validate(cursor) != nil {
		return nil, false, domain.ErrInvalid
	}
	var page []ConsoleMessage
	var more bool
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		params := sqlc.ConsoleMessageRowsParams{Tenant: c.Tenant, App: c.App, Account: c.User, Conversation: conversation, SingleID: single, RequireOwner: owner, FetchCount: int32(limit)}
		var source sqlc.ConsolePageConversationRow
		if single == "" {
			var err error
			source, err = q.ConsolePageConversation(ctx, sqlc.ConsolePageConversationParams{Tenant: c.Tenant, App: c.App, Account: c.User, Conversation: conversation, CursorID: cursor})
			if err != nil {
				return noRow(err, domain.ErrConversation)
			}
			if cursor != "" && !source.CursorTime.Valid {
				return domain.ErrFirstMessage
			}
			params.CursorTime = source.CursorTime
		}
		rows, err := q.ConsoleMessageRows(ctx, params)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			if single != "" {
				return domain.ErrMessage
			}
			return nil
		}
		conversation = rows[0].Conversation
		slices.Reverse(rows)
		// Console cursors are strictly time-based, even when rows share a timestamp.
		more = single == "" && len(rows) == limit && source.Oldest.Valid && source.Oldest.Time.Before(rows[0].CreatedAt.Time)
		page = make([]ConsoleMessage, len(rows))
		ids := make([]string, len(rows))
		byID := make(map[string]*Message, len(rows))
		positions := make(map[string]int, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
			positions[r.ID] = i
			page[i].Record = r
			page[i].MessagePageRow = sqlc.MessagePageRow{ID: r.ID, Query: r.Query, Answer: r.Answer, Inputs: r.Inputs, CreatedAt: r.CreatedAt, ParentID: r.ParentID,
				MessageTokens: r.MessageTokens, AnswerTokens: r.AnswerTokens, ProviderResponseLatency: r.ProviderResponseLatency, Status: r.Status, Error: r.Error, Metadata: r.Metadata}
			byID[r.ID] = &page[i].Message
		}
		feedbacks, err := q.ConsoleMessageFeedback(ctx, sqlc.ConsoleMessageFeedbackParams{App: c.App, Conversation: conversation, Ids: ids})
		if err != nil {
			return err
		}
		for _, f := range feedbacks {
			row := &page[positions[f.MessageID]]
			row.Feedbacks = append(row.Feedbacks, f)
		}
		return messageParts(ctx, q, c, conversation, ids, byID, true)
	})
	return page, more, err
}

type AgentExchange struct {
	Meta sqlc.LegacyAgentLogRow
	Message
}

func (s Store) LegacyLog(ctx context.Context, c domain.Caller, conversation, id string) (AgentExchange, error) {
	var log AgentExchange
	if !c.Valid() || c.Mode != "agent-chat" || c.Role != "account" || c.Origin != "debugger" || uuid.Validate(conversation) != nil || uuid.Validate(id) != nil {
		return log, domain.ErrInvalid
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LegacyAgentLog(ctx, sqlc.LegacyAgentLogParams{AppID: c.App, Tenant: c.Tenant, Viewer: c.User, Conversation: conversation, MessageID: id})
		if err != nil {
			return noRow(err, domain.ErrConversation)
		}
		if row.MessageID == "" {
			return domain.ErrMessage
		}
		if !row.HasConfig {
			return domain.ErrConfig
		}
		log.Meta = row
		return messageParts(ctx, q, c, conversation, []string{row.MessageID}, map[string]*Message{row.MessageID: &log.Message}, true)
	})
	return log, err
}
