package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func simple(row sqlc.ConversationPageRow) domain.Conversation {
	c := domain.Conversation{ID: row.ID, Name: row.Name, Inputs: json.RawMessage(row.Inputs), Status: row.Status, Created: row.CreatedAt.Time, Updated: row.UpdatedAt.Time}
	if row.Introduction != nil {
		c.Introduction = *row.Introduction
		c.HasIntro = true
	}
	return c
}

func (s Store) Conversations(ctx context.Context, c domain.Caller, sort, cursor string, limit int) ([]domain.Conversation, bool, error) {
	if !c.Valid() || limit < 1 || limit > 100 || !slices.Contains([]string{"created_at", "-created_at", "updated_at", "-updated_at"}, sort) {
		return nil, false, domain.ErrInvalid
	}
	arg := sqlc.ConversationPageParams{Tenant: c.Tenant, App: c.App, Origin: c.Origin, Actor: c.User, ActorRole: c.Role,
		Created: strings.TrimPrefix(sort, "-") == "created_at", Reverse: strings.HasPrefix(sort, "-"), CursorID: cursor, Limit: int32(limit + 1)}
	if cursor != "" {
		prev, err := s.Conversation(ctx, c, cursor)
		if errors.Is(err, domain.ErrConversation) || err == nil && prev.Origin != "" && prev.Origin != c.Origin {
			return nil, false, domain.ErrCursor
		}
		if err != nil {
			return nil, false, err
		}
		when := prev.Updated
		if arg.Created {
			when = prev.Created
		}
		arg.CursorTime = pgtype.Timestamp{Time: when, Valid: true}
	}
	rows, err := sqlc.New(s.Pool).ConversationPage(ctx, arg)
	if err != nil {
		return nil, false, err
	}
	page := make([]domain.Conversation, min(limit, len(rows)))
	for i := range page {
		page[i] = simple(rows[i])
	}
	return page, len(rows) > limit, nil
}

func (s Store) FirstQuery(ctx context.Context, c domain.Caller, id string) (string, error) {
	if !c.Valid() || uuid.Validate(id) != nil {
		return "", domain.ErrConversation
	}
	query, err := sqlc.New(s.Pool).ConversationNameSource(ctx, sqlc.ConversationNameSourceParams{Tenant: c.Tenant, App: c.App, ActorRole: c.Role, Actor: c.User, Conversation: id})
	return query, noRow(err, domain.ErrNoSource)
}

func (s Store) Rename(ctx context.Context, c domain.Caller, id, name string, automatic bool, expected string) (domain.Conversation, error) {
	if !c.Valid() || uuid.Validate(id) != nil {
		return domain.Conversation{}, domain.ErrConversation
	}
	if strings.TrimSpace(name) == "" || len([]rune(name)) > 255 || strings.ContainsRune(name, 0) {
		return domain.Conversation{}, domain.ErrInvalid
	}
	row, err := sqlc.New(s.Pool).RenameConversation(ctx, sqlc.RenameConversationParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id, Name: name, Automatic: automatic, ExpectedName: expected})
	if automatic && errors.Is(err, pgx.ErrNoRows) {
		return s.Conversation(ctx, c, id)
	}
	return simple(sqlc.ConversationPageRow(row)), noRow(err, domain.ErrConversation)
}

// Deleting a conversation owns its active workspace participants. An
// inconsistent binding must never retire a different tenant's workspace.
func (s Store) Delete(ctx context.Context, c domain.Caller, id string, closeCalls func(context.Context, pgx.Tx, run.Principal, string) error) error {
	if !c.Valid() || uuid.Validate(id) != nil {
		return domain.ErrConversation
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := closeCalls(ctx, tx, c.Principal, id); err != nil {
			return err
		}
		binding, err := q.DeleteOwnedConversation(ctx, sqlc.DeleteOwnedConversationParams{Tenant: c.Tenant, App: c.App, Actor: c.User, ActorRole: c.Role, Conversation: id})
		if err != nil {
			return noRow(err, domain.ErrConversation)
		}
		if err = q.EnqueueConversationDeletion(ctx, sqlc.EnqueueConversationDeletionParams{Tenant: c.Tenant, App: c.App, Conversation: id}); err != nil {
			return err
		}
		ids, err := q.RetireConversationWorkspaces(ctx, sqlc.RetireConversationWorkspacesParams{Tenant: c.Tenant, App: c.App, ConversationIds: []string{id}, Actor: c.User, ActorRole: c.StoredRole()})
		if err != nil {
			return err
		}
		if binding != "" && !slices.Contains(ids, binding) {
			return domain.ErrChanged
		}
		return nil
	})
}

func retireDebugWorkspaces(ctx context.Context, q *sqlc.Queries, c domain.Caller, current string) error {
	if !c.Valid() || c.Origin != "debugger" || c.Mode != "advanced-chat" {
		return domain.ErrInvalid
	}
	ids, err := q.LockChatflowDebugConversations(ctx, sqlc.LockChatflowDebugConversationsParams{Tenant: c.Tenant, App: c.App, Account: c.User, CurrentID: current})
	if err != nil || len(ids) == 0 {
		return err
	}
	_, err = q.RetireConversationWorkspaces(ctx, sqlc.RetireConversationWorkspacesParams{Tenant: c.Tenant, App: c.App, ConversationIds: ids, Actor: c.User, ActorRole: c.StoredRole()})
	return err
}

func (s Store) RetireChatflowDebug(ctx context.Context, c domain.Caller) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return retireDebugWorkspaces(ctx, sqlc.New(tx), c, "") })
}
