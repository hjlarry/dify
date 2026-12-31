package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The legacy table has no uniqueness constraint on message and source.
// Serialize create, update and removal on the owned message itself.
func (s Store) Feedback(ctx context.Context, c domain.Caller, message string, rating, content *string) error {
	return s.feedback(ctx, c, message, rating, content, false)
}

func (s Store) ConsoleFeedback(ctx context.Context, c domain.Caller, message string, rating, content *string) error {
	if !c.Principal.Valid() || c.Role != "account" || c.Origin != "debugger" {
		return domain.ErrMessage
	}
	return s.feedback(ctx, c, message, rating, content, true)
}

func (s Store) feedback(ctx context.Context, c domain.Caller, message string, rating, content *string, appWide bool) error {
	if !appWide && !c.Valid() || uuid.Validate(message) != nil {
		return domain.ErrMessage
	}
	if rating != nil && *rating != "like" && *rating != "dislike" {
		return domain.ErrInvalid
	}
	_, user, account := c.Sender()
	source := "user"
	if account != "" {
		source = "admin"
	}
	var conversation string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		if appWide {
			conversation, err = q.LockConsoleFeedbackTarget(ctx, sqlc.LockConsoleFeedbackTargetParams{Tenant: c.Tenant, App: c.App, Account: c.User, MessageID: message})
		} else {
			conversation, err = q.LockFeedbackTarget(ctx, sqlc.LockFeedbackTargetParams{Tenant: c.Tenant, App: c.App, ActorRole: c.Role, Actor: c.User, MessageID: message})
		}
		if err != nil {
			return noRow(err, domain.ErrMessage)
		}
		id, err := q.FeedbackBySender(ctx, sqlc.FeedbackBySenderParams{App: c.App, Conversation: conversation, MessageID: message, Actor: c.User, Source: source})
		if errors.Is(err, pgx.ErrNoRows) {
			if rating == nil {
				return domain.ErrRating
			}
			return q.CreateFeedback(ctx, sqlc.CreateFeedbackParams{App: c.App, Conversation: conversation, MessageID: message, Rating: *rating, Content: content, Source: source, EndUser: user, Account: account})
		}
		if err != nil {
			return err
		}
		var n int64
		if rating == nil {
			n, err = q.RevokeFeedback(ctx, sqlc.RevokeFeedbackParams{App: c.App, ID: id, MessageID: message})
		} else {
			n, err = q.ChangeFeedback(ctx, sqlc.ChangeFeedbackParams{App: c.App, ID: id, MessageID: message, Rating: *rating, Content: content})
		}
		if err == nil && n != 1 {
			return domain.ErrMessage
		}
		return err
	})
	if err == nil && !appWide && rating != nil {
		s.Events.Feedback(ctx, c.Tenant, c.App, telemetry.Feedback{Conversation: conversation, Message: message, User: c.User, Source: source, Rating: *rating, Content: content})
	}
	return err
}

func (s Store) Feedbacks(ctx context.Context, tenant, app string, page, limit int) ([]sqlc.AppFeedbacksRow, error) {
	if uuid.Validate(tenant) != nil || uuid.Validate(app) != nil || page < 1 || page > 1<<31-1 || limit < 1 || limit > 101 {
		return nil, domain.ErrInvalid
	}
	return sqlc.New(s.Pool).AppFeedbacks(ctx, sqlc.AppFeedbacksParams{Tenant: tenant, App: app, Limit: int32(limit), Offset: int64(page-1) * int64(limit)})
}
