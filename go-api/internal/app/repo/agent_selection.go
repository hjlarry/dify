package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Selection never creates a shared draft on a GET. Build drafts always
// require an explicit checkout by this editor and take no shared fallback.
func (s *Store) SelectAgentConfig(ctx context.Context, sc domain.Scope, in domain.ConfigSelection) (domain.ConfigVersion, error) {
	var out domain.ConfigVersion
	selectVersion := func(e agentEditor) error {
		out.Agent = e.sc.Agent
		if in.Version != "" {
			out.Kind, out.ID = "snapshot", in.Version
			return nil
		}
		if in.Build {
			d, err := e.draft(ctx, sc.Account)
			if err != nil {
				return missing(err, domain.ErrAgentVersion)
			}
			out.Kind, out.ID = "build_draft", d.ID
			return nil
		}
		if in.Write {
			d, err := e.ensureDraft(ctx, "")
			if err != nil {
				return err
			}
			out.Kind, out.ID = "draft", d.ID
			return nil
		}
		d, err := e.draft(ctx, "")
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if d.ID != "" && (e.active.Scope != "workflow_only" || e.active.VersionID == "" || d.Base == e.active.VersionID) {
			out.Kind, out.ID = "draft", d.ID
			return nil
		}
		if e.active.VersionID == "" {
			return domain.ErrAgentVersion
		}
		out.Kind, out.ID = "snapshot", e.active.VersionID
		return nil
	}
	if sc.Agent != "" {
		err := s.editAgent(ctx, sc, func(e agentEditor) error {
			if e.active.Scope == "workflow_only" && e.active.Backing == "" {
				head, err := e.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: sc.Tenant, Agent: sc.Agent})
				if err != nil {
					return err
				}
				if err = e.ensureRuntimeApp(ctx, head.IdentityDoc); err != nil {
					return err
				}
			}
			if _, err := e.q.AgentRuntimeApplication(ctx, sqlc.AgentRuntimeApplicationParams{Tenant: sc.Tenant, Agent: sc.Agent}); err != nil {
				return missing(err, domain.ErrAgentMissing)
			}
			return selectVersion(e)
		})
		return out, err
	}
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, a sqlc.LockAppRow) error {
		if !workflowApp(a.Mode) {
			return domain.ErrMissing
		}
		ref, err := q.NodeComposerSource(ctx, sqlc.NodeComposerSourceParams{Tenant: sc.Tenant, App: sc.App, Node: in.Node})
		if err != nil {
			return missing(err, domain.ErrMissing)
		}
		if ref.Binding == "" {
			return domain.ErrAgentUnbound
		}
		if ref.Agent == "" {
			return domain.ErrAgentMissing
		}
		sc.Agent = ref.Agent
		e, err := lockEditor(ctx, q, sc)
		if err != nil {
			return err
		}
		return selectVersion(e)
	})
	return out, err
}
