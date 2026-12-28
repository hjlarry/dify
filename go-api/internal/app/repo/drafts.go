package repo

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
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
		change, err = save(ctx, q, scope, app.Mode, old, in)
		return err
	})
	return change, err
}

func tenantEncrypt(ctx context.Context, q *sqlc.Queries, tenant string) func(string) (string, error) {
	var key *rsa.PublicKey
	return func(value string) (string, error) {
		if key == nil {
			public, err := q.WorkflowTenantPublicKey(ctx, tenant)
			if err != nil {
				return "", err
			}
			key, err = crypto.ParseRSAPublicKeyPEM([]byte(public))
			if err != nil {
				return "", err
			}
		}
		return crypto.EncryptTokenHybrid(value, key)
	}
}

func save(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string, old sqlc.Workflow, in domain.Draft) (domain.Change, error) {
	if _, err := domain.InspectGraph(in.Graph, in.Force); err != nil {
		return domain.Change{}, err
	}
	if err := domain.ValidateFeatures(in.Features); err != nil {
		return domain.Change{}, err
	}
	typ := "workflow"
	if mode == "advanced-chat" {
		typ = "chat"
	}
	next := sqlc.Workflow{Type: typ, Graph: string(in.Graph), Features: string(in.Features), EnvironmentVariables: old.EnvironmentVariables}
	if next.EnvironmentVariables == "" {
		next.EnvironmentVariables = "{}"
	}
	if in.Patch != nil {
		current, err := domain.ParseVariables(next.EnvironmentVariables)
		if err != nil {
			return domain.Change{}, err
		}
		env, err := current.Merge(*in.Patch, tenantEncrypt(ctx, q, scope.Tenant))
		if err != nil {
			return domain.Change{}, err
		}
		next.EnvironmentVariables, err = env.Serialize()
		if err != nil {
			return domain.Change{}, err
		}
	}
	conv, err := in.Conversation.Conversation()
	if err != nil {
		return domain.Change{}, err
	}
	next.ConversationVariables = conv
	row, err := writeDraft(ctx, q, scope, old, next)
	if err != nil {
		return domain.Change{}, err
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
