package repo

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func workflowApp(mode string) bool { return mode == "workflow" || mode == "advanced-chat" }

func draftForUpdate(ctx context.Context, q *sqlc.Queries, scope domain.Scope) (sqlc.Workflow, error) {
	draft, err := q.LockDraft(ctx, sqlc.LockDraftParams{Tenant: scope.Tenant, App: scope.App})
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.Workflow{}, nil
	}
	return draft, err
}

func (s *Store) SaveDraft(ctx context.Context, scope domain.Scope, in domain.Draft) (domain.Change, error) {
	var change domain.Change
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		old, err := draftForUpdate(ctx, q, scope)
		if err != nil {
			return err
		}
		if (in.Hash != nil) != old.ID.Valid {
			return domain.ErrDraftStale
		}
		if in.Hash != nil {
			hash, err := domain.GraphHash([]byte(old.Graph))
			if err != nil {
				return err
			}
			if hash != *in.Hash {
				return domain.ErrDraftStale
			}
		}
		change, err = s.save(ctx, q, scope, app.Mode, old, in)
		return err
	})
	return change, err
}

func (s *Store) tenantEncrypt(ctx context.Context, q *sqlc.Queries, tenant string) func(string) (string, error) {
	var encrypt func(string) (string, error)
	return func(value string) (string, error) {
		if encrypt == nil {
			public, err := q.TenantPublicKey(ctx, tenant)
			if err != nil {
				return "", err
			}
			encrypt, err = s.credentialKeys().Encryptor(ctx, tenant, public)
			if err != nil {
				return "", err
			}
		}
		return encrypt(value)
	}
}

func (s *Store) save(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string, old sqlc.Workflow, in domain.Draft) (domain.Change, error) {
	return s.saveDraft(ctx, q, scope, mode, old, in, nil)
}

func (s *Store) saveDraft(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string, old sqlc.Workflow, in domain.Draft, imports *workflowImport) (domain.Change, error) {
	graph, err := domain.InspectGraph(in.Graph, in.Force)
	if err != nil {
		return domain.Change{}, err
	}
	typ := "workflow"
	if mode == "advanced-chat" {
		typ = "chat"
	}
	next := sqlc.Workflow{Type: typ, Graph: string(in.Graph), EnvironmentVariables: old.EnvironmentVariables}
	if in.GraphOnly && old.ID.Valid {
		// A 1.21.1 canvas may flush after a version switch. Its hash covers
		// the graph only, so keep the separately saved settings under lock.
		next.Features = old.Features
		next.ConversationVariables = old.ConversationVariables
	} else {
		if err := domain.ValidateFeatures(in.Features); err != nil {
			return domain.Change{}, err
		}
		next.Features = string(in.Features)
		next.ConversationVariables, err = in.Conversation.Conversation()
		if err != nil {
			return domain.Change{}, err
		}
	}
	if next.EnvironmentVariables == "" {
		next.EnvironmentVariables = "{}"
	}
	if in.Patch != nil {
		if err := s.setEnvironment(ctx, q, scope, &next, *in.Patch, in.ReplaceEnvironment); err != nil {
			return domain.Change{}, err
		}
	}
	row, err := writeDraft(ctx, q, scope, old, next)
	if err != nil {
		return domain.Change{}, err
	}
	if err := syncBindings(ctx, q, scope, &row, graph, old.ID.Valid, imports); err != nil {
		return domain.Change{}, err
	}
	if mode == "workflow" && graph.Triggers > 0 {
		if err := syncTriggers(ctx, q, scope, graph, false); err != nil {
			return domain.Change{}, err
		}
	}
	return changed(row)
}

func writeDraft(ctx context.Context, q *sqlc.Queries, scope domain.Scope, old, next sqlc.Workflow) (sqlc.Workflow, error) {
	if err := lockFiles(ctx, q, scope, old, next); err != nil {
		return sqlc.Workflow{}, err
	}
	var row sqlc.Workflow
	var err error
	if !old.ID.Valid {
		row, err = q.InsertDraft(ctx, sqlc.InsertDraftParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account,
			WorkflowType: next.Type, Graph: next.Graph, Features: next.Features, EnvironmentVariables: next.EnvironmentVariables, ConversationVariables: next.ConversationVariables})
	} else {
		row, err = q.UpdateDraft(ctx, sqlc.UpdateDraftParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account, Workflow: old.ID.String(),
			Graph: next.Graph, Features: next.Features, EnvironmentVariables: next.EnvironmentVariables, ConversationVariables: next.ConversationVariables})
	}
	if err != nil {
		return row, err
	}
	return row, q.AppModified(ctx, sqlc.AppModifiedParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account})
}

func changed(w sqlc.Workflow) (domain.Change, error) {
	hash, err := domain.GraphHash([]byte(w.Graph))
	if err != nil {
		return domain.Change{}, err
	}
	return domain.Change{ID: w.ID.String(), Hash: hash, Created: w.CreatedAt.Time.Unix(), Updated: w.UpdatedAt.Time.Unix(), Number: w.VersionNumber}, nil
}

func fileIDs(w sqlc.Workflow) map[string]bool {
	found := map[string]bool{}
	var collect func(any)
	collect = func(v any) {
		switch data := v.(type) {
		case []any:
			for _, item := range data {
				collect(item)
			}
		case map[string]any:
			add := func(k string) {
				if id, _ := data[k].(string); id != "" {
					found[id] = true
				}
			}
			if data["icon_type"] == "image" {
				add("icon")
			}
			if data["file_kind"] == "tool_file" || data["transfer_method"] == "tool_file" {
				return
			}
			if data["file_kind"] == "upload_file" {
				add("file_id")
				return
			}
			switch data["transfer_method"] {
			case "local_file", "datasource_file":
				add("upload_file_id")
				add("real_file_id")
				if data["transfer_method"] == "datasource_file" {
					add("datasource_file_id")
				}
				for _, key := range []string{"reference", "related_id"} {
					if id, ok := data[key].(string); ok && uuid.Validate(id) == nil {
						found[id] = true
					}
				}
			}
			for _, item := range data {
				collect(item)
			}
		}
	}
	for _, payload := range []string{w.Graph, w.ConversationVariables} {
		var value any
		if json.Unmarshal([]byte(payload), &value) == nil {
			collect(value)
		}
	}
	return found
}

func lockFiles(ctx context.Context, q *sqlc.Queries, scope domain.Scope, old, next sqlc.Workflow) error {
	previous := fileIDs(old)
	for _, id := range slices.Sorted(maps.Keys(fileIDs(next))) {
		if previous[id] {
			continue
		}
		if uuid.Validate(id) != nil {
			return domain.Invalid("Invalid upload file reference.")
		}
		if _, err := q.AppIconOwned(ctx, sqlc.AppIconOwnedParams{Tenant: scope.Tenant, Icon: id}); err != nil {
			return missing(err, domain.Invalid("Invalid upload file reference."))
		}
	}
	return nil
}

func (s *Store) setEnvironment(ctx context.Context, q *sqlc.Queries, scope domain.Scope, next *sqlc.Workflow, patch domain.PatchVariables, replace bool) error {
	current, err := domain.ParseVariables(next.EnvironmentVariables)
	if err != nil {
		return err
	}
	if replace {
		if len(patch.Deleted) > 0 {
			return domain.Invalid("deleted_environment_variable_ids requires patch=true")
		}
		keep := map[string]bool{}
		for i := range patch.Upserts {
			if patch.Upserts[i].ID == "" {
				patch.Upserts[i].ID = uuid.NewString()
			}
			keep[patch.Upserts[i].ID] = true
		}
		for _, v := range current {
			if !keep[v.ID] {
				patch.Deleted = append(patch.Deleted, v.ID)
			}
		}
	}
	env, err := current.Merge(patch, s.tenantEncrypt(ctx, q, scope.Tenant))
	if err != nil {
		return err
	}
	next.EnvironmentVariables, err = env.Serialize()
	return err
}

// Edits from the settings panels lock and read the latest draft. Replaying a
// stale whole-canvas save here would lose concurrent graph or variable edits.
func (s *Store) EditDraft(ctx context.Context, scope domain.Scope, edit domain.DraftEdit) error {
	return s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		old, err := draftForUpdate(ctx, q, scope)
		if err != nil {
			return err
		}
		if !old.ID.Valid {
			return domain.ErrNoDraft
		}
		next := old
		if edit.Features != nil {
			if err := domain.ValidateFeatures(edit.Features); err != nil {
				return err
			}
			next.Features = string(edit.Features)
		}
		if edit.Environment != nil {
			if err := s.setEnvironment(ctx, q, scope, &next, *edit.Environment, edit.Replace); err != nil {
				return err
			}
		}
		if edit.Conversation != nil {
			next.ConversationVariables, err = edit.Conversation.Conversation()
			if err != nil {
				return err
			}
		}
		_, err = writeDraft(ctx, q, scope, old, next)
		return err
	})
}

func (s *Store) DebugConversation(ctx context.Context, scope domain.Scope) ([]domain.View, error) {
	items := []domain.View{}
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		draft, err := draftForUpdate(ctx, q, scope)
		if err != nil {
			return err
		}
		if !draft.ID.Valid {
			return domain.ErrNoDraft
		}
		vars, err := domain.ParseVariables(draft.ConversationVariables)
		if err != nil {
			return err
		}
		for _, v := range vars {
			value, err := json.Marshal(v.Value)
			if err != nil {
				return err
			}
			selector, err := json.Marshal([]string{"conversation", v.Name})
			if err != nil {
				return err
			}
			if err := q.PrefillConversation(ctx, sqlc.PrefillConversationParams{Tenant: scope.Tenant, Account: scope.Account, App: scope.App, Name: v.Name,
				Description: v.Description, Selector: string(selector), ValueType: v.Type, Value: string(value)}); err != nil {
				return err
			}
		}
		rows, err := q.DebugConversation(ctx, sqlc.DebugConversationParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account})
		if err != nil {
			return err
		}
		for _, v := range rows {
			typ := v.ValueType
			if typ == "integer" || typ == "float" {
				typ = "number"
			}
			if !json.Valid([]byte(v.Value)) || !json.Valid([]byte(v.Selector)) {
				return domain.Invalid("Invalid draft variable.")
			}
			items = append(items, domain.View{"id": v.ID, "name": v.Name, "type": "conversation", "description": v.Description,
				"selector": json.RawMessage(v.Selector), "value_type": typ, "value": json.RawMessage(v.Value), "edited": v.Edited,
				"visible": v.Visible, "is_truncated": v.FileID.Valid, "full_content": nil})
		}
		return nil
	})
	return items, err
}

// An encrypted empty secret reads back as empty. Only the distinction between
// empty and set leaves the repository, never the decrypted value.
func (s *Store) DraftEnvironment(ctx context.Context, scope domain.Scope) (domain.Variables, error) {
	q := sqlc.New(s.Pool)
	raw, err := q.DraftEnvironment(ctx, sqlc.DraftEnvironmentParams{Tenant: scope.Tenant, App: scope.App})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNoDraft
	}
	if err != nil {
		return nil, err
	}
	env, err := s.readEnvironment(ctx, q, scope, raw, true)
	if err != nil {
		return nil, err
	}
	public := env.Public()
	for i, v := range env {
		if v.Type == "secret" && v.Value == "" {
			public[i].Value = ""
		}
	}
	return public, nil
}
