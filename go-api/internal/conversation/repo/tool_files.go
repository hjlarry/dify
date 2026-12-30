package repo

import (
	"context"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (s Store) CreateToolFile(ctx context.Context, j run.Job, f knowledge.Upload) error {
	o := j.Owner
	if j.PluginCallback() {
		return s.SaveGrantedFile(ctx, domain.FileOwner{Tenant: o.Tenant, User: o.User, Role: o.Role}, f)
	}
	if !o.ToolOwner(j.Message) || o.Valid() || uuid.Validate(j.Task) != nil || f.Tenant != o.Tenant || f.Actor != o.User || f.Conversation != o.Conversation || f.Size < 0 || f.Size > math.MaxInt32 {
		return domain.ErrFile
	}
	n, err := sqlc.New(s.Pool).InsertAgentToolFile(ctx, sqlc.InsertAgentToolFileParams{FileID: f.ID, Name: f.Name, Size: int32(f.Size), Media: f.Media, ObjectKey: f.Key,
		Tenant: o.Tenant, App: o.App, Mode: o.Mode, Actor: o.User, ActorRole: o.Role, MessageID: j.Message, Task: j.Task, Conversation: o.Conversation})
	if err == nil && n != 1 {
		return domain.ErrChanged
	}
	return err
}

func (s Store) AttachToolFiles(ctx context.Context, t domain.Turn, files []engine.File) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if !t.Caller.Valid() || !t.Owner().ToolOwner(t.Message) {
		return nil, domain.ErrInvalid
	}
	ids := make([]string, len(files))
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for i, f := range files {
			if f.TransferMethod != "tool_file" || uuid.Validate(f.RelatedID()) != nil {
				return domain.ErrFile
			}
			ids[i] = uuid.NewString()
			n, err := q.AttachAgentToolFile(ctx, sqlc.AttachAgentToolFileParams{ID: ids[i], Kind: f.Type, Creator: t.StoredRole(), FileID: f.RelatedID(), Tenant: t.Tenant, App: t.App, Mode: t.Mode, Actor: t.User, ActorRole: t.Role, MessageID: t.Message, Task: t.Task, Conversation: t.Conversation})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrFile
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}
