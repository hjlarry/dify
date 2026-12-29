package repo

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type MemoryTurn struct {
	ID, User, Assistant string
	Files               []sqlc.MessagePageFilesRow
}

// History includes the in-progress row in the window, but leaves its query
// to the prompt builder. A nil UUID follows chronological service API turns.
// A SQL NULL marks the beginning of a branch in WebApp and the debugger.
func (s Runs) History(ctx context.Context, o domain.RunOwner, message string, limit int) ([]MemoryTurn, error) {
	return s.thread(ctx, o, message, limit, false)
}

// AnswerHistory includes the latest answer, omitting a pending placeholder.
func (s Runs) AnswerHistory(ctx context.Context, o domain.RunOwner, latest string) ([]MemoryTurn, error) {
	return s.thread(ctx, o, latest, 3, true)
}

func (s Runs) thread(ctx context.Context, o domain.RunOwner, message string, limit int, answered bool) ([]MemoryTurn, error) {
	if !o.Principal().Valid() || uuid.Validate(o.Conversation) != nil || uuid.Validate(message) != nil {
		return nil, domain.ErrNoRun
	}
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	q := sqlc.New(s.Pool)
	rows, err := q.ChatMemory(ctx, sqlc.ChatMemoryParams{Tenant: o.Tenant, App: o.App, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User, MessageID: message, WindowSize: int32(limit)})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].ID != message {
		return nil, domain.ErrNoRun
	}
	var turns []MemoryTurn
	var ids []string
	next := rows[0].ID
	if !answered || rows[0].Answer == "" && rows[0].AnswerTokens == 0 {
		next = rows[0].ParentID
		rows = rows[1:]
	}
	for _, row := range rows {
		if next == "" {
			break
		}
		if next != uuid.Nil.String() && next != row.ID {
			continue
		}
		ids = append(ids, row.ID)
		turns = append(turns, MemoryTurn{ID: row.ID, User: row.Query, Assistant: row.Answer})
		next = row.ParentID
	}
	if len(ids) == 0 {
		return nil, nil
	}
	files, err := q.MessagePageFiles(ctx, sqlc.MessagePageFilesParams{Tenant: o.Tenant, App: o.App, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User, Messages: ids})
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		i := slices.Index(ids, file.MessageID)
		if i >= 0 {
			turns[i].Files = append(turns[i].Files, file)
		}
	}
	slices.Reverse(turns)
	return turns, nil
}
func (s Runs) RetrievedImages(ctx context.Context, o domain.RunOwner, segment string, direct []string) ([]string, error) {
	if !o.Principal().Valid() || uuid.Validate(segment) != nil || o.Run == "" && len(direct) == 0 {
		return nil, nil
	}
	return sqlc.New(s.Pool).RetrievedImages(ctx, sqlc.RetrievedImagesParams{Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Role, Segment: segment, RunID: o.Run, Workflow: o.Workflow, DirectIds: direct})
}
