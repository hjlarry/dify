package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type JobReply struct {
	ID, Conversation, Answer string
	Saved                    bool
}

func (s Store) OpenJobReply(ctx context.Context, p run.Principal, id, message string) (JobReply, error) {
	row, err := sqlc.New(s.Pool).OpenJobReply(ctx, sqlc.OpenJobReplyParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.Role, RunID: id, MessageID: message})
	if errors.Is(err, pgx.ErrNoRows) {
		return JobReply{}, nil
	}
	return JobReply{ID: row.ID, Conversation: row.Conversation, Answer: row.Answer, Saved: row.Saved}, err
}
func (s Store) OpenJobStalled(ctx context.Context, p run.Principal, id string, before time.Time) (bool, error) {
	stalled, err := sqlc.New(s.Pool).OpenJobStalled(ctx, sqlc.OpenJobStalledParams{Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.Role, RunID: id, Before: pgtype.Timestamp{Time: before.UTC(), Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return stalled, err
}
