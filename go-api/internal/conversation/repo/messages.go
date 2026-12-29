package repo

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Message struct {
	sqlc.MessagePageRow
	Files    []sqlc.MessagePageFilesRow
	Thoughts []sqlc.MessagePageThoughtsRow
	Forms    []sqlc.MessagePageFormsRow
}

// Messages loads a consistent page with bounded batch queries. File URL
// restoration runs after this read-only transaction is closed.
func (s Store) Messages(ctx context.Context, c domain.Caller, id, cursor string, limit int) ([]Message, bool, error) {
	if !c.Valid() || limit < 1 || limit > 100 {
		return nil, false, domain.ErrInvalid
	}
	if id == "" {
		return []Message{}, false, nil
	}
	if uuid.Validate(id) != nil {
		return nil, false, domain.ErrConversation
	}
	if cursor != "" && uuid.Validate(cursor) != nil {
		return nil, false, domain.ErrFirstMessage
	}
	var page []Message
	var more bool
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.OwnedConversation(ctx, sqlc.OwnedConversationParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id}); err != nil {
			return noRow(err, domain.ErrConversation)
		}
		arg := sqlc.MessagePageParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id, CursorID: cursor, Limit: int32(limit + 1)}
		if cursor != "" {
			stamp, err := q.OwnedMessageCursor(ctx, sqlc.OwnedMessageCursorParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id, MessageID: cursor})
			if err != nil {
				return noRow(err, domain.ErrFirstMessage)
			}
			arg.CursorTime = stamp
		}
		rows, err := q.MessagePage(ctx, arg)
		if err != nil || len(rows) == 0 {
			return err
		}
		more = len(rows) > limit
		rows = rows[:min(len(rows), limit)]
		slices.Reverse(rows)
		ids := make([]string, len(rows))
		byID := make(map[string]*Message, len(rows))
		page = make([]Message, len(rows))
		for i, m := range rows {
			ids[i] = m.ID
			page[i].MessagePageRow = m
			byID[m.ID] = &page[i]
		}
		return messageParts(ctx, q, c, id, ids, byID, false)
	})
	return page, more, err
}

// Load only rows from the already authorized page, on its original snapshot.
func messageParts(ctx context.Context, q *sqlc.Queries, c domain.Caller, id string, ids []string, byID map[string]*Message, console bool) error {
	filter := sqlc.MessagePageFilesParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id, Messages: ids, ConsoleView: console}
	files, err := q.MessagePageFiles(ctx, filter)
	if err != nil {
		return err
	}
	for _, f := range files {
		item := byID[f.MessageID]
		item.Files = append(item.Files, f)
	}
	thoughts, err := q.MessagePageThoughts(ctx, sqlc.MessagePageThoughtsParams(filter))
	if err != nil {
		return err
	}
	for _, t := range thoughts {
		item := byID[t.MessageID]
		item.Thoughts = append(item.Thoughts, t)
	}
	return pageForms(ctx, q, c, id, ids, byID)
}

func pageForms(ctx context.Context, q *sqlc.Queries, c domain.Caller, conversation string, ids []string, byID map[string]*Message) error {
	if c.Mode != "advanced-chat" || len(ids) == 0 {
		return nil
	}
	forms, err := q.MessagePageForms(ctx, sqlc.MessagePageFormsParams{Tenant: c.Tenant, App: c.App, Conversation: conversation, Console: c.Role == "account", Messages: ids})
	if err != nil {
		return err
	}
	for _, r := range forms {
		item := byID[r.MessageID]
		item.Forms = append(item.Forms, r)
	}
	return nil
}
