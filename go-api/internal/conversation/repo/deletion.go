package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Deletion struct {
	Tenant, App, Conversation, Token string
}

func (s Store) RecoverDeletions(ctx context.Context, batch int32) error {
	_, err := sqlc.New(s.Pool).RecoverConversationDeletions(ctx, batch)
	return err
}

func (s Store) ClaimDeletion(ctx context.Context) (*Deletion, error) {
	token := uuid.NewString()
	row, err := sqlc.New(s.Pool).ClaimConversationDeletion(ctx, token)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Deletion{Tenant: row.Tenant, App: row.App, Conversation: row.Conversation, Token: token}, nil
}

func (s Store) FinishDeletion(ctx context.Context, d Deletion, done bool) error {
	q := sqlc.New(s.Pool)
	var n int64
	var err error
	if done {
		n, err = q.FinishConversationDeletion(ctx, sqlc.FinishConversationDeletionParams{Conversation: d.Conversation, Token: d.Token})
	} else {
		n, err = q.RetryConversationDeletion(ctx, sqlc.RetryConversationDeletionParams{Conversation: d.Conversation, Token: d.Token})
	}
	if err == nil && n != 1 {
		return domain.ErrChanged
	}
	return err
}
