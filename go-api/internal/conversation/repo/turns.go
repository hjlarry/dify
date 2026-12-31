package repo

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/repo/guestaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type Store struct {
	Pool   *pgxpool.Pool
	Events *telemetry.Enterprise
}

func noRow(err, missing error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	return err
}

func (s Store) Conversation(ctx context.Context, c domain.Caller, id string) (domain.Conversation, error) {
	if !c.Valid() || uuid.Validate(id) != nil {
		return domain.Conversation{}, domain.ErrConversation
	}
	row, err := sqlc.New(s.Pool).OwnedConversation(ctx, sqlc.OwnedConversationParams{Tenant: c.Tenant, App: c.App, ActorRole: c.Role, Actor: c.User, Conversation: id})
	if err != nil {
		return domain.Conversation{}, noRow(err, domain.ErrConversation)
	}
	return domain.Conversation{ID: row.ID, Mode: row.Mode, Name: row.Name, Inputs: json.RawMessage(row.Inputs), Status: row.Status,
		Origin: row.Origin, HasIntro: row.HasIntro, Introduction: row.Introduction, ModelConfig: row.ModelConfig, Overrides: row.Overrides, Binding: row.Binding, Created: row.CreatedAt.Time, Updated: row.UpdatedAt.Time}, nil
}

// Parent null starts a new branch. The nil UUID follows chronological
// predecessors for API clients that never supply parent_message_id.
func dialogue(ctx context.Context, q *sqlc.Queries, t *domain.Turn) (int, error) {
	if t.Parent == "" {
		return 1, nil
	}
	rows, err := q.ChatParents(ctx, sqlc.ChatParentsParams{Tenant: t.Tenant, App: t.App, Conversation: t.Conversation, ActorRole: t.Role, Actor: t.User})
	if err != nil {
		return 0, err
	}
	next, round := t.Parent, 1
	for _, m := range rows {
		if next != uuid.Nil.String() && m.ID != next {
			continue
		}
		next = m.ParentID
		round++
		if next == "" {
			break
		}
	}
	if round == 1 && t.Parent != uuid.Nil.String() {
		return 0, domain.ErrParent
	}
	return round, nil
}

func (s Store) Prepare(ctx context.Context, r domain.Request) (domain.Turn, domain.Conversation, error) {
	t, err := domain.NewTurn(r)
	var prev domain.Conversation
	if err != nil {
		return t, prev, err
	}
	if !t.Fresh {
		prev, err = s.Conversation(ctx, t.Caller, t.Conversation)
		// The HTTP controller validates a supplied conversation before generation.
		if err != nil {
			return t, prev, err
		} else if prev.Status != "normal" {
			return t, prev, domain.ErrCompleted
		}
	}
	if t.Fresh {
		if t.Parent != "" && t.Parent != uuid.Nil.String() {
			return t, prev, domain.ErrParent
		}
		t.Conversation = uuid.NewString()
		return t, prev, nil
	}
	t.Round, err = dialogue(ctx, sqlc.New(s.Pool), &t)
	return t, prev, err
}

func lockFiles(ctx context.Context, q *sqlc.Queries, t *domain.Turn) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(t.Inputs, &fields) != nil || fields == nil {
		return domain.ErrInvalid
	}
	uploads, tools := map[string]bool{}, map[string]bool{}
	collect := func(f engine.File) error {
		id := f.RelatedID()
		if id == "" && f.TransferMethod == "remote_url" {
			return nil
		}
		if uuid.Validate(id) != nil {
			return domain.ErrFile
		}
		if f.TransferMethod == "tool_file" {
			tools[id] = true
		} else {
			uploads[id] = true
		}
		return nil
	}
	for _, f := range t.Files {
		if err := collect(f); err != nil {
			return err
		}
	}
	for _, b := range fields {
		var items []json.RawMessage
		if len(b) > 0 && b[0] == '[' {
			if err := json.Unmarshal(b, &items); err != nil {
				return domain.ErrInvalid
			}
		} else {
			items = []json.RawMessage{b}
		}
		for _, item := range items {
			var meta struct {
				Identity string `json:"dify_model_identity"`
			}
			if json.Unmarshal(item, &meta) != nil || meta.Identity != "__dify__file__" {
				continue
			}
			var f engine.File
			if json.Unmarshal(item, &f) != nil || collect(f) != nil {
				return domain.ErrFile
			}
		}
	}
	if len(uploads) > 0 {
		ids, err := q.LockChatUploads(ctx, sqlc.LockChatUploadsParams{Tenant: t.Tenant, Actor: t.User, ActorRole: t.Role, Files: slices.Sorted(maps.Keys(uploads)), Defaults: t.Defaults})
		if err != nil {
			return err
		}
		if len(ids) != len(uploads) {
			return domain.ErrFile
		}
	}
	if len(tools) > 0 {
		ids, err := q.LockChatToolFiles(ctx, sqlc.LockChatToolFilesParams{Tenant: t.Tenant, Actor: t.User, ActorRole: t.Role, Files: slices.Sorted(maps.Keys(tools))})
		if err != nil {
			return err
		}
		if len(ids) != len(tools) {
			return domain.ErrFile
		}
	}
	return nil
}

// Begin runs inside the app admission transaction for both Chatflow and
// direct model calls. No task is visible without its associated message.
func Begin(ctx context.Context, q *sqlc.Queries, t *domain.Turn) error {
	if !t.Caller.Valid() || uuid.Validate(t.Message) != nil || uuid.Validate(t.Conversation) != nil || uuid.Validate(t.Task) != nil {
		return domain.ErrInvalid
	}
	source, user, account := t.Sender()
	var n int64
	var err error
	if t.Fresh {
		n, err = q.InsertChatConversation(ctx, sqlc.InsertChatConversationParams{Conversation: t.Conversation, App: t.App, Mode: t.Mode, Name: t.Name(), Inputs: string(t.Inputs),
			Source: source, EndUser: user, Account: account, Origin: t.Origin, Introduction: t.Introduction, ModelConfig: t.ModelConfig, Provider: t.Provider, ModelID: t.Model, Overrides: t.Overrides})
	} else {
		n, err = q.TouchOwnedConversation(ctx, sqlc.TouchOwnedConversationParams{Tenant: t.Tenant, App: t.App, ActorRole: t.Role, Actor: t.User, Conversation: t.Conversation})
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrConversation
	}
	if t.Fresh && t.Connections != nil {
		if t.Mode != "advanced-chat" || t.Origin != "web-app" || t.Role != "end-user" || !t.Connections.ValidFor(t.Owner().Guest(), t.Connections.Workflow) {
			return domain.ErrChanged
		}
		if err = guestaccess.Initialize(ctx, q, *t.Connections, t.Conversation); err != nil {
			return err
		}
	}
	// A new debug conversation supersedes the editor's previous workspaces.
	// Keep retirement in the message transaction so a rejected run cannot
	// discard the previous sandbox.
	if t.Fresh && t.Mode == "advanced-chat" && t.Origin == "debugger" {
		if err = retireDebugWorkspaces(ctx, q, t.Caller, t.Conversation); err != nil {
			return err
		}
	}
	if !t.Fresh {
		round, err := dialogue(ctx, q, t)
		if err != nil {
			return err
		}
		if round != t.Round {
			return domain.ErrChanged
		}
	}
	if err = lockFiles(ctx, q, t); err != nil {
		return err
	}
	overrides := t.Overrides
	if t.Mode == "advanced-chat" {
		overrides = ""
	}
	created, err := q.InsertChatMessage(ctx, sqlc.InsertChatMessageParams{MessageID: t.Message, App: t.App, Conversation: t.Conversation, Mode: t.Mode, RunID: t.Run, Preset: t.Preset,
		ParentID: t.Parent, Provider: t.Provider, ModelID: t.Model, Overrides: overrides, Source: source, EndUser: user, Account: account,
		Origin: t.Origin, Inputs: string(t.Inputs), Query: t.Query, Agent: t.Mode == "agent-chat" || t.Mode == "agent"})
	if err != nil {
		return err
	}
	t.Created = created.Time
	for _, f := range t.Files {
		if err = q.InsertChatFile(ctx, sqlc.InsertChatFileParams{ID: uuid.NewString(), MessageID: t.Message, Kind: f.Type, Transfer: f.TransferMethod,
			Url: f.RemoteURL, FileID: f.RelatedID(), ActorRole: t.StoredRole(), Actor: t.User, Side: "user"}); err != nil {
			return err
		}
	}
	return nil
}

// SavePreset commits a moderated input as a normal reply without creating
// a run or billing any nodes. Recheck the rule after the external evaluation.
func (s Store) SavePreset(ctx context.Context, t *domain.Turn, workflow string) error {
	if t.Mode != "advanced-chat" || t.Run != "" || t.Preset == "" {
		return domain.ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockChatApp(ctx, sqlc.LockChatAppParams{Tenant: t.Tenant, App: t.App, Mode: t.Mode, Actor: t.User, ActorRole: t.Role}); err != nil {
			return noRow(err, domain.ErrChanged)
		}
		row, err := q.ExecutionDefinition(ctx, sqlc.ExecutionDefinitionParams{Tenant: t.Tenant, App: t.App, Actor: t.User, ActorRole: t.Role, Workflow: workflow, Draft: t.Origin == "debugger"})
		if err != nil {
			return noRow(err, domain.ErrChanged)
		}
		if row.ID != workflow || row.Features != t.Overrides {
			return domain.ErrChanged
		}
		if t.Connections != nil {
			if t.Connections.Workflow != workflow {
				return domain.ErrChanged
			}
			if err = guestaccess.Lock(ctx, q, *t.Connections); err != nil {
				return err
			}
		}
		return Begin(ctx, q, t)
	})
}
