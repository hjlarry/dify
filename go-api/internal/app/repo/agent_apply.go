package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (e agentEditor) buildSource(ctx context.Context) (domain.BuildSource, error) {
	var out domain.BuildSource
	d, err := e.draft(ctx, e.sc.Account)
	if err != nil {
		return out, missing(err, domain.ErrAgentVersion)
	}
	out = domain.BuildSource{Agent: e.sc.Agent, App: e.sc.App, Draft: d.ID, Base: d.Base, Home: d.Home, Config: d.ConfigSnapshot}
	b, err := e.sandbox(ctx, d, false)
	if errors.Is(err, domain.ErrBuildSandbox) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Binding, out.Workspace, out.Ref = d.Binding, b.Workspace, b.BackendBindingRef
	return out, nil
}

func (s *Store) PrepareBuildApply(ctx context.Context, sc domain.Scope) (domain.BuildSource, error) {
	var out domain.BuildSource
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		var err error
		out, err = e.buildSource(ctx)
		return err
	})
	return out, err
}

func (e agentEditor) retirePreviews(ctx context.Context, shared sqlc.EditorDraftRow, editor string) error {
	sc, q := e.sc, e.q
	rows, err := q.LockAgentPreviews(ctx, sqlc.LockAgentPreviewsParams{Tenant: sc.Tenant, Agent: sc.Agent, Editor: editor, RuntimeApp: sc.App})
	if err != nil {
		return err
	}
	for _, row := range rows {
		workspace, err := q.LockPreviewWorkspace(ctx, sqlc.LockPreviewWorkspaceParams{Tenant: sc.Tenant, App: row.App, Agent: sc.Agent, Binding: row.Binding, Conversation: row.Conversation, Home: shared.Home, Draft: shared.ID})
		if err != nil {
			return missing(err, domain.ErrBuildSandbox)
		}
		if err = e.retireBinding(ctx, row.Binding, workspace); err != nil {
			return err
		}
		if err = requireAgentWrite(q.ClearAgentPreview(ctx, sqlc.ClearAgentPreviewParams{App: row.App, Binding: row.Binding, Conversation: row.Conversation})); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ApplyBuild(ctx context.Context, sc domain.Scope, expected domain.BuildSource, home domain.BuildHome) (domain.AgentDraft, error) {
	var out domain.AgentDraft
	staged := false
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		current, err := e.buildSource(ctx)
		if errors.Is(err, domain.ErrAgentVersion) {
			return domain.ErrAgentChanged
		}
		if err != nil {
			return err
		}
		if current != expected || current.Binding == "" {
			return domain.ErrAgentChanged
		}
		shared, err := e.ensureDraft(ctx, "")
		if err != nil {
			return err
		}
		next := shared
		next.ConfigSnapshot, err = current.Apply(shared.ConfigSnapshot)
		if err != nil {
			return err
		}
		config, err := domain.StoredComposer(next.ConfigSnapshot)
		if err != nil {
			return err
		}
		if err = e.checkResources(ctx, config); err != nil {
			return err
		}
		if err = e.retirePreviews(ctx, shared, ""); err != nil {
			return err
		}
		if err = e.retireBinding(ctx, current.Binding, current.Workspace); err != nil {
			return err
		}
		if home.ID != "" {
			if err = e.q.InsertAgentHome(ctx, sqlc.InsertAgentHomeParams{Tenant: sc.Tenant, Agent: sc.Agent, Home: home.ID, Ref: home.Ref}); err != nil {
				return err
			}
		}
		next.Base, next.Home = current.Base, home.ID
		next, err = e.save(ctx, "", sc.Account, shared, next)
		if err != nil {
			return err
		}
		matches := next.Home == e.active.Home && config.SameConfig(e.active.Config)
		if err = e.q.SetAgentDraftState(ctx, sqlc.SetAgentDraftStateParams{Tenant: sc.Tenant, Agent: sc.Agent, Account: sc.Account, Matches: matches}); err != nil {
			return err
		}
		if err = e.q.DropEditorBuild(ctx, sqlc.DropEditorBuildParams{Tenant: sc.Tenant, Agent: sc.Agent, Draft: current.Draft, Account: sc.Account}); err != nil {
			return err
		}
		if _, err = advanceComposer(ctx, e.q, sc.Tenant, "agent:"+sc.Agent, false); err != nil {
			return err
		}
		out = draftResponse(next)
		staged = true
		return nil
	})
	if errors.Is(err, domain.ErrAgentMissing) {
		return out, domain.ErrAgentChanged
	}
	// Once Commit was issued, a lost acknowledgement cannot prove rollback.
	if err != nil && staged && !errors.Is(err, pgx.ErrTxCommitRollback) {
		return out, errors.Join(domain.ErrApplyCommit, err)
	}
	return out, err
}
