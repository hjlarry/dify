package repo

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Only used for a newly created target. Copy the ordered set into its editable
// list, then freeze that same set when the target has a published version.
func copyAgentSkills(ctx context.Context, q *sqlc.Queries, sc domain.Scope, source, version, target, head string) error {
	ids, err := q.AgentSkillCopySource(ctx, sqlc.AgentSkillCopySourceParams{Tenant: sc.Tenant, Agent: source, VersionID: version})
	if err != nil || len(ids) == 0 {
		return err
	}
	if err = q.AddAgentSkills(ctx, sqlc.AddAgentSkillsParams{Tenant: sc.Tenant, Agent: target, Account: sc.Account, Ids: ids}); err != nil {
		return err
	}
	if head == "" {
		return nil
	}
	return q.SnapshotAgentSkills(ctx, sqlc.SnapshotAgentSkillsParams{Tenant: sc.Tenant, Agent: target, Actor: sc.Account, VersionID: head})
}

func (s *Store) CopyRosterToNode(ctx context.Context, sc domain.Scope, node string, copy domain.NodeCopy) (domain.View, error) {
	var out domain.View
	err := s.editNode(ctx, sc, node, func(n nodeEditor) error {
		if n.binding.ID == "" {
			return domain.ComposerParameterError("Workflow agent binding not found")
		}
		if n.binding.BindingType != "inline_agent" || copy.Key == "" {
			if err := n.copyRoster(ctx, copy); err != nil {
				return err
			}
		}
		state, err := n.read(ctx, "")
		if err != nil {
			return err
		}
		out = state.Response()
		return nil
	})
	return out, err
}

func (n *nodeEditor) copyRoster(ctx context.Context, req domain.NodeCopy) error {
	b := n.binding
	if b.BindingType != "roster_agent" {
		return domain.ComposerError("Workflow agent node must be bound to a roster agent.")
	}
	if b.Agent != req.Source {
		return domain.ComposerError("Source agent does not match the current workflow node binding.")
	}
	e, err := n.boundAgent(ctx)
	if err != nil {
		return err
	}
	ids, err := n.q.ComposerCallTargets(ctx, sqlc.ComposerCallTargetsParams{Tenant: n.sc.Tenant, Targets: []string{b.Agent}})
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return domain.ComposerError("Source agent must have a published config snapshot.")
	}
	if req.Version != "" && req.Version != e.active.VersionID {
		return domain.ErrAgentChanged
	}
	source, err := n.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: n.sc.Tenant, Agent: b.Agent})
	if err != nil {
		return err
	}
	var m domain.AgentMetadata
	if err = json.Unmarshal([]byte(source.IdentityDoc), &m); err != nil {
		return err
	}
	copied, err := domain.StoredComposer(e.active.Config)
	if err != nil {
		return err
	}
	data, err := json.Marshal(copied.Soul)
	if err != nil {
		return err
	}
	ref, err := n.newInline(ctx, m, string(data), false)
	if err != nil {
		return err
	}
	if err = copyAgentSkills(ctx, n.q, n.sc, b.Agent, e.active.VersionID, ref.Agent, ref.Snapshot); err != nil {
		return err
	}
	if err = n.saveJob(ctx, domain.AgentComposer{}, ref); err != nil {
		return err
	}
	_, err = advanceComposer(ctx, n.q, n.sc.Tenant, "workflow:"+b.ID, copied.DelegationChanged(domain.AgentComposer{}))
	return err
}
