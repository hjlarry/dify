package repo

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type localizedPackage struct {
	meta     domain.AgentMetadata
	config   string
	warnings []domain.View
}

type workflowImport struct {
	nodes    map[string]domain.NodePackage
	local    map[string]localizedPackage
	warnings []domain.View
}

func (p *workflowImport) materialize(ctx context.Context, n nodeEditor, g domain.Graph, entry domain.NodePackage) error {
	sc, q := n.sc, n.q
	if entry.RosterID != "" {
		ref := domain.AgentReference{Kind: "roster_agent", Agent: entry.RosterID}
		current, err := resolveAgent(ctx, q, sc, n.workflow.ID.String(), n.node, ref)
		if err != nil {
			return missing(err, domain.Invalid("Workflow Agent node "+n.node+" references an unavailable or unpublished Agent."))
		}
		ref.Snapshot = current.SnapshotID
		return n.installPackageBinding(ctx, g, ref, entry.Job)
	}
	pkg := entry.Package
	local, ok := p.local[entry.Ref]
	if !ok {
		meta, err := pkg.WorkflowMetadata()
		if err != nil {
			return err
		}
		if err = checkIcon(ctx, q, sc.Tenant, meta.IconType, meta.Icon); err != nil {
			if !errors.Is(err, domain.ErrIcon) {
				return err
			}
			meta.IconType, meta.Icon, meta.IconBackground = nil, nil, nil
		}
		facts, err := localAgentReferences(ctx, q, sc, pkg)
		if err != nil {
			return err
		}
		config, warnings, err := pkg.Resolve("agent_packages."+entry.Ref, facts)
		if err != nil {
			return err
		}
		local = localizedPackage{meta, config, warnings}
		p.local[entry.Ref] = local
	}
	ref, err := n.newInline(ctx, local.meta, local.config, true)
	if err != nil {
		return err
	}
	sc.Agent = ref.Agent
	missingSkills, err := importAgentSkills(ctx, q, sc, ref.Snapshot, pkg.WorkspaceSkills)
	if err != nil {
		return err
	}
	p.warnings = append(p.warnings, local.warnings...)
	p.warnings = append(p.warnings, missingSkills...)
	return n.installPackageBinding(ctx, g, ref, entry.Job)
}
func (n nodeEditor) installPackageBinding(ctx context.Context, g domain.Graph, ref domain.AgentReference, config map[string]any) error {
	sc, q := n.sc, n.q
	job, err := g.InstallBinding(n.node, ref, config)
	if err != nil {
		return err
	}
	return requireAgentWrite(q.PutDraftBinding(ctx, sqlc.PutDraftBindingParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account, Workflow: n.workflow.ID.String(), Node: n.node, Kind: ref.Kind, Agent: ref.Agent, Snapshot: ref.Snapshot, Job: job}))
}
