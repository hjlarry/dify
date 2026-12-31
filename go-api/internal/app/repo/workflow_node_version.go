package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// A roster write inherits delegation from the active source, never from a
// pinned old version. Do not overwrite a concurrent change in its editor.
func (n nodeEditor) versionChange(ctx context.Context, e agentEditor, c domain.AgentComposer, visible domain.Filter) (domain.AgentDraftChange, string, error) {
	var change domain.AgentDraftChange
	b := n.binding
	inline := b.BindingType == "inline_agent"
	scope := "agent:" + b.Agent
	if inline {
		scope = "workflow:" + b.ID
	}
	rev, err := n.q.ReadComposerRevision(ctx, sqlc.ReadComposerRevisionParams{Tenant: n.sc.Tenant, Scope: scope})
	if err != nil {
		return change, scope, err
	}
	if err = c.CheckRevision(rev.Revision, rev.Managed, false); err != nil {
		return change, scope, err
	}
	var current domain.AgentComposer
	if inline {
		current, _, _, err = n.inlineSoul(ctx, e)
	} else {
		if e.active.Config == "" {
			return change, scope, domain.ErrAgentVersion
		}
		current, err = domain.NodeComposerSoul(e.active.Config, "")
		if err == nil {
			editable, err := e.composer(ctx)
			if err != nil {
				return change, scope, err
			}
			if current.DelegationChanged(editable.config) {
				return change, scope, domain.ErrAgentChanged
			}
		}
	}
	if err != nil {
		return change, scope, err
	}
	change, err = c.SharedChange(current, nil)
	if err != nil {
		return change, scope, err
	}
	if err = checkCallTargets(ctx, n.q, e.sc, change.Targets, visible); err != nil {
		return change, scope, err
	}
	if !inline && change.Managed {
		return change, scope, domain.ComposerError("Edit delegation settings in the source Agent Composer.")
	}
	return change, scope, c.CheckRevision(rev.Revision, rev.Managed, change.Managed)
}

func (s *Store) SaveNodeVersion(ctx context.Context, sc domain.Scope, node string, c domain.AgentComposer, visible domain.Filter) (domain.View, error) {
	var result domain.View
	err := s.editNode(ctx, sc, node, func(n nodeEditor) error {
		b := n.binding
		if b.ID == "" {
			return domain.ComposerParameterError("Workflow agent binding not found")
		}
		op := "save_current_version"
		if c.Input["save_strategy"] == "save_as_new_version" {
			if b.Agent == "" || c.Soul == nil {
				return domain.ComposerParameterError("agent_id and agent_soul are required")
			}
			op = "save_new_version"
		}
		if c.Soul == nil {
			return domain.ComposerParameterError("agent_soul is required")
		}
		e, err := n.boundAgent(ctx)
		if err != nil {
			return err
		}
		old, err := n.version(ctx, b.Snapshot)
		if err != nil {
			return err
		}
		change, scope, err := n.versionChange(ctx, e, c, visible)
		if err != nil {
			return err
		}
		merged, err := domain.StoredComposer(change.Config)
		if err != nil {
			return err
		}
		if err = e.checkResources(ctx, merged); err != nil {
			return err
		}
		targets, _ := callObservations(ctx, n.q, sc.Tenant, merged.CallTargets(b.Agent), false)
		if findings := merged.CallFindings(b.Agent, targets); len(findings) != 0 {
			return &domain.CallReport{Source: b.Agent, Name: e.active.Name, Maintainer: e.active.Editor, Node: node, SourceVersion: b.Snapshot, Inline: b.BindingType == "inline_agent", Findings: findings}
		}
		v, err := e.writeVersion(ctx, versionWrite{Config: change.Config, Previous: b.Snapshot, Before: old.ConfigSnapshot, Home: old.Home, Note: c.VersionNote(), WithSummary: true, Operation: op, HasModel: merged.Soul["model"] != nil})
		if err != nil {
			return err
		}
		if e.active.Scope == "roster" && e.active.OwnerApp != "" {
			if err = spaceaccess.SyncApp(ctx, n.q, sc.Tenant, e.sc.App, sc.Account, "agent", merged.Spaces); err != nil {
				return missing(err, domain.ErrUnavailableSpace)
			}
		}
		if err = n.q.SnapshotAgentSkills(ctx, sqlc.SnapshotAgentSkillsParams{Tenant: sc.Tenant, Agent: b.Agent, VersionID: v.ID, Actor: sc.Account}); err != nil {
			return err
		}
		if err = n.saveJob(ctx, c, domain.AgentReference{Kind: b.BindingType, Agent: b.Agent, Snapshot: v.ID}); err != nil {
			return err
		}
		if _, err = advanceComposer(ctx, n.q, sc.Tenant, scope, change.Managed); err != nil {
			return err
		}
		state, err := n.read(ctx, "")
		if err != nil {
			return err
		}
		result = state.Saved(nil)
		return nil
	})
	return result, err
}
