package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// AgentVersion resolves only the participant of this exact conversation.
// A broken pointer must never silently switch callers to the latest config.
func (s Store) AgentVersion(ctx context.Context, t domain.Turn) (domain.AgentVersion, error) {
	var v domain.AgentVersion
	if !t.Caller.Valid() || t.Mode != "agent" || t.Origin == "debugger" || uuid.Validate(t.Conversation) != nil {
		return v, domain.ErrInvalid
	}
	participant := ""
	if !t.Fresh {
		c, err := s.Conversation(ctx, t.Caller, t.Conversation)
		if err != nil {
			return v, err
		}
		if c.Mode != t.Mode || c.Status != "normal" {
			return v, domain.ErrConversation
		}
		participant = c.Binding
	}
	row, err := sqlc.New(s.Pool).PublishedConversationAgent(ctx, sqlc.PublishedConversationAgentParams{Tenant: t.Tenant, App: t.App, Conversation: t.Conversation, Participant: participant})
	if errors.Is(err, pgx.ErrNoRows) {
		if participant != "" {
			return v, run.ErrAgentBinding
		}
		return v, domain.ErrAgentNotPublished
	}
	if err != nil {
		return v, err
	}
	return domain.AgentVersion{Agent: row.AgentID, Snapshot: row.SnapshotID, Home: row.HomeID, Config: row.ConfigSnapshot}, nil
}

func (s Store) DeleteAgentAnswer(ctx context.Context, t domain.Turn, id string) error {
	if !t.Caller.Valid() || t.Mode != "agent" || uuid.Validate(id) != nil {
		return domain.ErrInvalid
	}
	n, err := sqlc.New(s.Pool).DeleteAgentAnswerSegment(ctx, sqlc.DeleteAgentAnswerSegmentParams{Tenant: t.Tenant, App: t.App, Conversation: t.Conversation, ActorRole: t.Role, Actor: t.User, MessageID: t.Message, Task: t.Task, Thought: id})
	if err == nil && n != 1 {
		err = domain.ErrChanged
	}
	return err
}
