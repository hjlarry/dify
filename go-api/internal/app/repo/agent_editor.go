package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// All editor mutations take locks in the order Agent, draft, workspace.
// A shared draft has no owner. A personal draft must match both owner fields.
type agentEditor struct {
	q      *sqlc.Queries
	sc     domain.Scope
	active sqlc.LockAgentEditorRow
}

func lockEditor(ctx context.Context, q *sqlc.Queries, sc domain.Scope) (agentEditor, error) {
	active, err := q.LockAgentEditor(ctx, sqlc.LockAgentEditorParams{Tenant: sc.Tenant, Agent: sc.Agent})
	sc.App = active.App
	return agentEditor{q, sc, active}, missing(err, domain.ErrAgentMissing)
}

func (s *Store) editAgent(ctx context.Context, sc domain.Scope, fn func(agentEditor) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		e, err := lockEditor(ctx, sqlc.New(tx), sc)
		if err != nil {
			return err
		}
		return fn(e)
	})
}

func draftResponse(d sqlc.EditorDraftRow) domain.AgentDraft {
	return domain.AgentDraft{Variant: "agent_app", Summary: json.RawMessage(d.Summary), Soul: json.RawMessage(d.ConfigSnapshot)}
}

func (e agentEditor) draft(ctx context.Context, owner string) (sqlc.EditorDraftRow, error) {
	return e.q.EditorDraft(ctx, sqlc.EditorDraftParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent, OwnerID: owner})
}

func lockAddedAgentFiles(ctx context.Context, q *sqlc.Queries, tenant, before, after string) error {
	files, err := domain.AddedAgentUploads(before, after)
	if err != nil || len(files) == 0 {
		return err
	}
	ids, err := q.LockDebugUploads(ctx, sqlc.LockDebugUploadsParams{Tenant: tenant, Files: files})
	if err != nil {
		return err
	}
	return domain.MissingAgentFiles(files, ids)
}

func (e agentEditor) save(ctx context.Context, owner, actor string, prev, next sqlc.EditorDraftRow) (sqlc.EditorDraftRow, error) {
	if err := lockAddedAgentFiles(ctx, e.q, e.sc.Tenant, prev.ConfigSnapshot, next.ConfigSnapshot); err != nil {
		return prev, err
	}
	id := prev.ID
	if id == "" {
		id = uuid.NewString()
	}
	n, err := e.q.WriteEditorDraft(ctx, sqlc.WriteEditorDraftParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent, Draft: id, OwnerID: owner, Actor: actor, Base: next.Base, Config: next.ConfigSnapshot, Home: next.Home, Binding: next.Binding})
	if err != nil {
		return prev, err
	}
	if n != 1 {
		return prev, domain.ErrAgentChanged
	}
	return e.draft(ctx, owner)
}

// Only a workflow-owned shared draft follows the currently pinned snapshot
// automatically. Roster drafts keep edits based on older versions.
func (e agentEditor) ensureDraft(ctx context.Context, owner string) (sqlc.EditorDraftRow, error) {
	prev, err := e.draft(ctx, owner)
	actor := e.sc.Account
	if err == nil {
		if owner != "" || e.active.Scope != "workflow_only" || prev.Base == e.active.VersionID || e.active.VersionID == "" {
			return prev, nil
		}
		if e.active.Editor != "" {
			actor = e.active.Editor
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return prev, err
	}
	if e.active.Config == "" {
		return prev, domain.ErrAgentVersion
	}
	next := sqlc.EditorDraftRow{ConfigSnapshot: e.active.Config, Base: e.active.VersionID, Home: e.active.Home, Binding: prev.Binding}
	return e.save(ctx, owner, actor, prev, next)
}

func (s *Store) BuildDraft(ctx context.Context, sc domain.Scope) (domain.AgentDraft, error) {
	e := agentEditor{q: sqlc.New(s.Pool), sc: sc}
	d, err := e.draft(ctx, sc.Account)
	return draftResponse(d), missing(err, domain.ErrAgentVersion)
}

func (e agentEditor) sandbox(ctx context.Context, d sqlc.EditorDraftRow, refresh bool) (sqlc.LockBuildSandboxRow, error) {
	if e.sc.App == "" || d.Binding == "" {
		return sqlc.LockBuildSandboxRow{}, domain.ErrBuildSandbox
	}
	b, err := e.q.LockBuildSandbox(ctx, sqlc.LockBuildSandboxParams{Tenant: e.sc.Tenant, App: e.sc.App, Agent: e.sc.Agent, Binding: d.Binding, Draft: d.ID, Home: d.Home, Refresh: refresh})
	return b, missing(err, domain.ErrBuildSandbox)
}

func (e agentEditor) retire(ctx context.Context, d sqlc.EditorDraftRow, refresh bool) error {
	if d.Binding == "" {
		return nil
	}
	b, err := e.sandbox(ctx, d, refresh)
	if err != nil {
		return err
	}
	return e.retireBinding(ctx, d.Binding, b.Workspace)
}

func (e agentEditor) retireBinding(ctx context.Context, binding, workspace string) error {
	n, err := e.q.RetireBuildSandbox(ctx, sqlc.RetireBuildSandboxParams{Tenant: e.sc.Tenant, Binding: binding})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrBuildSandbox
	}
	return e.q.RetireEmptyAgentWorkspaces(ctx, sqlc.RetireEmptyAgentWorkspacesParams{Tenant: e.sc.Tenant, Workspaces: []string{workspace}})
}

func (s *Store) CheckoutBuild(ctx context.Context, sc domain.Scope, force bool) (domain.AgentDraft, error) {
	var out domain.AgentDraft
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		shared, err := e.ensureDraft(ctx, "")
		if err != nil {
			return err
		}
		prev, err := e.draft(ctx, sc.Account)
		if err == nil && !force {
			out = draftResponse(prev)
			return nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = e.retire(ctx, prev, false); err != nil {
			return err
		}
		shared.Binding = ""
		next, err := e.save(ctx, sc.Account, sc.Account, prev, shared)
		out = draftResponse(next)
		return err
	})
	return out, err
}

func (s *Store) DiscardBuild(ctx context.Context, sc domain.Scope) error {
	return s.editAgent(ctx, sc, func(e agentEditor) error {
		d, err := e.draft(ctx, sc.Account)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = e.retire(ctx, d, false); err != nil {
			return err
		}
		return e.q.DropEditorBuild(ctx, sqlc.DropEditorBuildParams{Tenant: sc.Tenant, Agent: sc.Agent, Draft: d.ID, Account: sc.Account})
	})
}

func (s *Store) RefreshBuild(ctx context.Context, sc domain.Scope) (string, error) {
	var conversation string
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		if e.sc.App == "" {
			return domain.ErrAgentMissing
		}
		d, err := e.draft(ctx, sc.Account)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if d.Binding != "" {
			if err = e.retire(ctx, d, true); err != nil {
				return err
			}
			if err = e.q.DetachEditorBuild(ctx, sqlc.DetachEditorBuildParams{Tenant: sc.Tenant, Agent: sc.Agent, Draft: d.ID, Account: sc.Account}); err != nil {
				return err
			}
		}
		conversation, err = startDebugThread(ctx, e.q, e.sc, "debug_build")
		return err
	})
	return conversation, err
}

// Classic datasets may still be incomplete during editing. Selected Dify
// applications and non-placeholder control spaces must be usable now.
func (e agentEditor) checkResources(ctx context.Context, c domain.AgentComposer) error {
	if err := checkComposerApps(ctx, e.q, e.sc.Tenant, c.ToolApps); err != nil {
		return err
	}
	for _, id := range c.Spaces {
		_, err := e.q.IssuablePreviewSpace(ctx, sqlc.IssuablePreviewSpaceParams{Tenant: e.sc.Tenant, Actor: e.sc.Account, Control: id})
		if err != nil {
			return missing(err, domain.ErrUnavailableSpace)
		}
	}
	return nil
}

func (s *Store) SaveBuild(ctx context.Context, sc domain.Scope, c domain.AgentComposer) (domain.AgentDraft, error) {
	var out domain.AgentDraft
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		if err := e.checkResources(ctx, c); err != nil {
			return err
		}
		prev, err := e.ensureDraft(ctx, sc.Account)
		if err != nil {
			return err
		}
		next := prev
		next.ConfigSnapshot, err = c.MergeDraft(prev.ConfigSnapshot, true)
		if err != nil {
			return err
		}
		if next.Base == "" {
			next.Base = e.active.VersionID
		}
		stored, err := e.save(ctx, sc.Account, sc.Account, prev, next)
		out = draftResponse(stored)
		return err
	})
	return out, err
}
