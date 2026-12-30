// Package guestaccess checks the non-secret references shared between a
// Chatflow turn and its Web workflow run, inside the caller's transaction.
package guestaccess

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func Lock(ctx context.Context, q *sqlc.Queries, e connection.Execution) error {
	_, err := q.LockConnectionGuest(ctx, sqlc.LockConnectionGuestParams{App: e.App, Tenant: e.Tenant, Visitor: e.User})
	if errors.Is(err, pgx.ErrNoRows) {
		return connection.ErrIdentity
	}
	if err != nil {
		return err
	}
	for _, row := range e.Selections {
		_, err = q.LockRunGuestChoice(ctx, sqlc.LockRunGuestChoiceParams{Tenant: e.Tenant, Visitor: e.User, Connection: row.ID, Provider: row.Provider})
		if errors.Is(err, pgx.ErrNoRows) {
			return connection.ErrConflict
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func Initialize(ctx context.Context, q *sqlc.Queries, e connection.Execution, conversation string) error {
	for _, row := range e.Selections {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		if err = q.AddGuestConversationChoice(ctx, sqlc.AddGuestConversationChoiceParams{ID: id.String(), Tenant: e.Tenant, App: e.App, Workflow: e.Workflow, Node: row.Node, Provider: row.Provider, Connection: row.ID, Conversation: conversation}); err != nil {
			return err
		}
	}
	return nil
}
