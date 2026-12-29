package repo

import (
	"context"
	"encoding/json"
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

// Pending tool updates are restricted to the same message. The surrounding
// transaction also consumes its live task or rolls back every write here.
func settleAgent(ctx context.Context, q *sqlc.Queries, t domain.Turn, x *domain.AgentSettlement) error {
	s := x.Session
	o := s.Scope.Owner
	if t.Mode != "agent" || o != t.Owner() || t.Task != s.Scope.Task || t.Message != s.Scope.Message || s.Agent != s.Scope.AppAgent || s.SnapshotID != s.Scope.AppVersion {
		return domain.ErrInvalid
	}
	for _, row := range x.Pending {
		meta, err := json.Marshal(row.Meta)
		if err != nil || row.Message != t.Message || domain.Activity(string(meta)) == nil {
			return domain.ErrInvalid
		}
		if _, err = q.SettleAgentTool(ctx, sqlc.SettleAgentToolParams{Meta: string(meta), Thought: row.ID, MessageID: t.Message}); err != nil {
			return err
		}
	}
	if x.State == nil {
		return nil
	}
	data, err := json.Marshal(x.State)
	if err != nil {
		return err
	}
	n, err := q.SaveConversationAgent(ctx, sqlc.SaveConversationAgentParams{VersionKind: s.Scope.VersionKind(),
		State: string(data), Participant: s.Participant, Tenant: o.Tenant, App: o.App, Agent: s.Agent, Snapshot: s.SnapshotID, BindingRef: s.BackendRef,
		Previous: s.Previous, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User, MessageID: t.Message, Task: t.Task, Settling: true,
	})
	if err == nil && n != 1 {
		return run.ErrAgentConflict
	}
	x.Saved = err == nil
	return err
}

// AgentDebugVersion resolves only the generation selected by the editor.
// The session allocator verifies the same mapping again under its lock.
func (s Store) AgentDebugVersion(ctx context.Context, t domain.Turn, d domain.AgentConfigTarget) (domain.AgentVersion, error) {
	var v domain.AgentVersion
	if !t.Caller.Valid() || t.Mode != "agent" || t.Origin != "debugger" || t.Fresh || uuid.Validate(t.Conversation) != nil ||
		d.Validate() != nil || d.Tenant != t.Tenant || d.User != t.User || d.Kind == "snapshot" {
		return v, domain.ErrInvalid
	}
	row, err := sqlc.New(s.Pool).LockDebugAgentGeneration(ctx, sqlc.LockDebugAgentGenerationParams{Tenant: t.Tenant, App: t.App, Agent: d.Agent, Actor: t.User, Conversation: t.Conversation, VersionKind: d.Kind, Snapshot: d.Version})
	if err != nil {
		return v, noRow(err, domain.ErrConfigVersion)
	}
	return domain.AgentVersion{Agent: d.Agent, Snapshot: d.Version, DraftKind: d.Kind, Home: row.HomeID, Config: row.ConfigSnapshot}, nil
}
