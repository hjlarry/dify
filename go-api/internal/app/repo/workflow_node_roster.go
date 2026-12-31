package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) PrepareNodeRoster(ctx context.Context, sc domain.Scope, node string, c domain.AgentComposer, visible domain.Filter) (domain.RosterSource, error) {
	var out domain.RosterSource
	err := s.editNode(ctx, sc, node, func(n nodeEditor) error {
		var err error
		out, _, err = n.rosterSource(ctx, c, visible)
		return err
	})
	return out, err
}

// Resolve inherited files, calls and identity twice. External tool and space
// permission checks run between these transactions without holding row locks.
func (n nodeEditor) rosterSource(ctx context.Context, c domain.AgentComposer, visible domain.Filter) (domain.RosterSource, bool, error) {
	b := n.binding
	out := domain.RosterSource{Workflow: n.workflow.ID.String(), Binding: b.ID, Kind: b.BindingType, Agent: b.Agent, Version: b.Snapshot}
	create := c.Input["save_strategy"] == "save_as_new_agent"
	if create && c.Soul == nil {
		return out, false, domain.ComposerParameterError("agent_soul is required")
	}
	if !create && b.ID == "" {
		return out, false, domain.ComposerParameterError("Workflow agent binding not found")
	}
	current, err := domain.StoredComposer("{}")
	if err != nil {
		return out, false, err
	}
	rev := sqlc.ReadComposerRevisionRow{Revision: "0"}
	if b.ID != "" {
		e, err := n.boundAgent(ctx)
		if err != nil {
			return out, false, err
		}
		inline := b.BindingType == "inline_agent"
		scope := "agent:" + b.Agent
		if inline {
			scope = "workflow:" + b.ID
		}
		rev, err = n.q.ReadComposerRevision(ctx, sqlc.ReadComposerRevisionParams{Tenant: n.sc.Tenant, Scope: scope})
		if err != nil {
			return out, false, err
		}
		if err = c.CheckRevision(rev.Revision, rev.Managed, false); err != nil {
			return out, false, err
		}
		scratch := !inline && c.NodeBinding().Kind == "inline_agent"
		if !scratch || !create {
			var previous sqlc.NodeEditorVersionRow
			if inline {
				current, previous, _, err = n.inlineSoul(ctx, e)
			} else {
				previous, err = n.version(ctx, b.Snapshot)
				if err == nil && !scratch {
					current, err = domain.NodeComposerSoul(previous.ConfigSnapshot, "")
				}
			}
			if err != nil {
				return out, false, err
			}
			out.Config = previous.ConfigSnapshot
		}
		if !create {
			source, err := n.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: n.sc.Tenant, Agent: b.Agent})
			if err != nil {
				return out, false, err
			}
			out.Identity = source.IdentityDoc
		}
	}
	if c.Soul == nil {
		return out, false, nil
	}
	change, err := c.SharedChange(current, nil)
	if err != nil {
		return out, false, err
	}
	sc := n.sc
	if b.BindingType == "inline_agent" {
		sc.Agent = b.Agent
	}
	if err = checkCallTargets(ctx, n.q, sc, change.Targets, visible); err != nil {
		return out, false, err
	}
	if err = c.CheckRevision(rev.Revision, rev.Managed, change.Managed); err != nil {
		return out, false, err
	}
	out.Config = change.Config
	return out, change.Managed, nil
}

func (s *Store) SaveNodeRoster(ctx context.Context, sc domain.Scope, node string, c domain.AgentComposer, visible domain.Filter, expected domain.RosterSource) (domain.View, domain.Scope, error) {
	var out domain.View
	var created domain.Scope
	err := s.editNode(ctx, sc, node, func(n nodeEditor) error {
		source, changed, err := n.rosterSource(ctx, c, visible)
		if err != nil {
			return err
		}
		if source != expected {
			return domain.ErrAgentChanged
		}
		meta, err := c.RosterMetadata(source.Identity)
		if err != nil {
			return err
		}
		merged, err := domain.StoredComposer(source.Config)
		if err != nil {
			return err
		}
		created = sc
		if err = createRosterAgent(ctx, n.q, &created, meta, nil); err != nil {
			return err
		}
		e, err := lockEditor(ctx, n.q, created)
		if err != nil {
			return err
		}
		if err = e.checkResources(ctx, merged); err != nil {
			return err
		}
		targets, _ := callObservations(ctx, n.q, sc.Tenant, merged.CallTargets(created.Agent), false)
		if findings := merged.CallFindings(created.Agent, targets); len(findings) > 0 {
			return &domain.CallReport{Source: created.Agent, Name: e.active.Name, Node: node, Maintainer: sc.Account, Findings: findings}
		}
		op := "save_to_roster"
		if c.Input["save_strategy"] == "save_as_new_agent" {
			op = "save_new_agent"
		}
		v, err := e.writeVersion(ctx, versionWrite{Previous: e.active.VersionID, Before: e.active.Config, Config: source.Config, Operation: op, WithSummary: true, Note: c.VersionNote(), HasModel: merged.Soul["model"] != nil})
		if err != nil {
			return err
		}
		if err = spaceaccess.SyncApp(ctx, n.q, sc.Tenant, created.App, sc.Account, "agent", merged.Spaces); err != nil {
			return missing(err, domain.ErrUnavailableSpace)
		}
		if source.Agent != "" && source.Version != "" {
			if err = copyAgentSkills(ctx, n.q, sc, source.Agent, source.Version, created.Agent, v.ID); err != nil {
				return err
			}
		}
		if err = n.saveJob(ctx, c, domain.AgentReference{Kind: "roster_agent", Agent: created.Agent, Snapshot: v.ID}); err != nil {
			return err
		}
		if source.Kind == "inline_agent" {
			if _, err = advanceComposer(ctx, n.q, sc.Tenant, "workflow:"+source.Binding, changed); err != nil {
				return err
			}
			if err = retireDisplaced(ctx, n.q, sc, []string{source.Agent}); err != nil {
				return err
			}
		}
		if _, err = advanceComposer(ctx, n.q, sc.Tenant, "agent:"+created.Agent, merged.DelegationChanged(domain.AgentComposer{})); err != nil {
			return err
		}
		state, err := n.read(ctx, "")
		if err != nil {
			return err
		}
		out = state.Saved(nil)
		return nil
	})
	if err != nil {
		return nil, domain.Scope{}, err
	}
	return out, created, nil
}
