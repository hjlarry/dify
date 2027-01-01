package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func readBindings(ctx context.Context, q *sqlc.Queries, s domain.Scope, w sqlc.Workflow) (map[string]sqlc.WorkflowAgentBindingsRow, error) {
	rows, err := q.WorkflowAgentBindings(ctx, sqlc.WorkflowAgentBindingsParams{Tenant: s.Tenant, App: s.App, Workflow: w.ID.String(), Version: w.Version})
	if err != nil {
		return nil, err
	}
	byNode := make(map[string]sqlc.WorkflowAgentBindingsRow, len(rows))
	for _, r := range rows {
		byNode[r.NodeID] = r
	}
	return byNode, nil
}

func resolveAgent(ctx context.Context, q *sqlc.Queries, s domain.Scope, draft, id string, ref domain.AgentReference) (sqlc.ResolveGraphAgentRow, error) {
	if uuid.Validate(ref.Agent) != nil || ref.Snapshot != "" && uuid.Validate(ref.Snapshot) != nil {
		return sqlc.ResolveGraphAgentRow{}, domain.Invalid("Invalid Agent binding.")
	}
	return q.ResolveGraphAgent(ctx, sqlc.ResolveGraphAgentParams{Tenant: s.Tenant, App: s.App, Draft: draft, Node: &id, Kind: ref.Kind, Agent: ref.Agent, Snapshot: ref.Snapshot})
}

func syncBindings(ctx context.Context, q *sqlc.Queries, s domain.Scope, w *sqlc.Workflow, g domain.Graph, update bool, imports *workflowImport) error {
	if !update && len(g.Native)+len(g.External) == 0 {
		return nil
	}
	existing, err := readBindings(ctx, q, s, *w)
	if err != nil {
		return err
	}
	if update {
		keep := append(append([]string{}, g.Native...), g.External...)
		if imports != nil {
			keep = []string{}
		}
		if err := q.PruneDraftBindings(ctx, sqlc.PruneDraftBindingsParams{Tenant: s.Tenant, App: s.App, Workflow: w.ID.String(), Nodes: keep}); err != nil {
			return err
		}
	}
	for _, id := range g.External {
		prior := existing[id]
		if imports != nil {
			prior = sqlc.WorkflowAgentBindingsRow{}
		}
		epoch, err := saveExternalBinding(ctx, q, s, *w, g.ExternalNode(id), prior)
		if err != nil {
			return err
		}
		if imports != nil && epoch == "" {
			imports.warnings = append(imports.warnings, domain.View{"code": "external_agent_unconnected", "path": "workflow.graph.nodes." + id + ".data.agent_binding", "message": "Original External Agent unavailable. Select an accessible asset before publishing."})
		}
	}
	for _, id := range g.Native {
		if imports != nil {
			if item, ok := imports.nodes[id]; ok {
				if err = imports.materialize(ctx, nodeEditor{sc: s, q: q, node: id, workflow: *w}, g, item); err != nil {
					return err
				}
			}
			continue
		}
		ref, err := g.AgentReference(id)
		if err != nil {
			return err
		}
		prior, found := existing[id]
		if prior.SnapshotID == "" && len(prior.ExternalJobConfig) > 2 {
			prior, found = sqlc.WorkflowAgentBindingsRow{}, false
		}
		if ref.Kind == "" {
			if !found {
				continue
			}
			ref = domain.AgentReference{Kind: prior.BindingType, Agent: prior.AgentID, Snapshot: prior.SnapshotID}
		}
		same := found && prior.BindingType == ref.Kind && prior.AgentID == ref.Agent
		if same && ref.Kind == "inline_agent" {
			delete(existing, id)
			// Canvas autosaves may echo a stale snapshot after the Agent editor has
			// advanced its own binding. Only the Agent editor can move that pointer.
			ref.Snapshot = prior.SnapshotID
		}
		snapshot, err := resolveAgent(ctx, q, s, w.ID.String(), id, ref)
		switch {
		case err == nil:
			ref.Snapshot = snapshot.SnapshotID
		case same && ref.Kind == "roster_agent" && errors.Is(err, pgx.ErrNoRows):
			// An archived roster Agent may remain in an existing draft; this is a
			// saved identity only. Publishing always requires a callable release.
			ref.Snapshot = prior.SnapshotID
		default:
			return missing(err, domain.Invalid("Workflow Agent node "+id+" references an unavailable or unpublished Agent."))
		}
		job, err := g.AgentJob(id, prior.NodeJobConfig, ref)
		if err != nil {
			return err
		}
		n, err := q.PutDraftBinding(ctx, sqlc.PutDraftBindingParams{Tenant: s.Tenant, App: s.App, Account: s.Account, Workflow: w.ID.String(), Node: id, Kind: ref.Kind, Agent: ref.Agent, Snapshot: ref.Snapshot, Job: job})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDraftStale
		}
	}
	var displaced []string
	for _, old := range existing {
		if old.BindingType == "inline_agent" && old.AgentID != "" {
			displaced = append(displaced, old.AgentID)
		}
	}
	if err = retireDisplaced(ctx, q, s, displaced); err != nil {
		return err
	}
	if len(g.Native)+len(g.External) == 0 {
		return nil
	}
	w.Graph, err = g.GraphJSON()
	if err != nil {
		return err
	}
	n, err := q.SetDraftAgentGraph(ctx, sqlc.SetDraftAgentGraphParams{Tenant: s.Tenant, App: s.App, Workflow: w.ID.String(), Graph: w.Graph})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrDraftStale
	}
	return nil
}

func copyBindings(ctx context.Context, q *sqlc.Queries, s domain.Scope, src, dst sqlc.Workflow, checks map[string][]domain.AgentToolIssue) error {
	graph, err := domain.InspectGraph([]byte(src.Graph), true)
	if err != nil {
		return err
	}
	var prior map[string]sqlc.WorkflowAgentBindingsRow
	if dst.Version == "draft" {
		if len(graph.External) > 0 {
			prior, err = readBindings(ctx, q, s, dst)
			if err != nil {
				return err
			}
		}
		if err = dropBindings(ctx, q, s, dst); err != nil {
			return err
		}
	}
	if len(graph.Native)+len(graph.External) == 0 {
		return err
	}
	bindings, err := readBindings(ctx, q, s, src)
	if err != nil {
		return err
	}
	if err = copyExternalBindings(ctx, q, s, graph, src, dst, bindings, prior); err != nil {
		return err
	}
	if len(graph.Native) == 0 {
		return nil
	}
	draft := src
	publishing := dst.Version != "draft"
	if !publishing {
		draft = dst
	} else if issues := workflowCalls(ctx, q, s, src, graph, bindings, true); len(issues) > 0 {
		return issues
	}
	for _, id := range graph.Native {
		b, ok := bindings[id]
		if !ok {
			return domain.Invalid("Workflow Agent node " + id + " requires a binding before publishing.")
		}
		ref := domain.AgentReference{Kind: b.BindingType, Agent: b.AgentID, Snapshot: b.SnapshotID}
		if publishing || ref.Kind == "roster_agent" {
			active, err := resolveAgent(ctx, q, s, draft.ID.String(), id, ref)
			if err != nil {
				return missing(err, domain.Invalid("Workflow Agent node "+id+" references an unavailable or unpublished Agent."))
			}
			if publishing {
				if err := graph.ValidateAgentRoutes(id); err != nil {
					return err
				}
				c, err := domain.StoredComposer(active.ConfigSnapshot)
				if err != nil {
					return err
				}
				job, err := domain.StoredNodeJob(b.NodeJobConfig)
				if err != nil {
					return err
				}
				c.Input["node_job"] = job
				if err = c.CheckNodePublication(id, active.SnapshotID, checks); err != nil {
					return err
				}
				if err = checkComposerApps(ctx, q, s.Tenant, c.ToolApps); err != nil {
					return err
				}
				if err = c.CheckMentionAssets(id, func() ([]string, error) {
					rows, err := q.RuntimeAgentSkills(ctx, sqlc.RuntimeAgentSkillsParams{Tenant: s.Tenant, Agent: b.AgentID, Snapshot: active.SnapshotID})
					if err != nil {
						return nil, err
					}
					names := make([]string, 0, len(rows))
					for _, r := range rows {
						names = append(names, r.Name)
					}
					return names, nil
				}); err != nil {
					return err
				}
				ref.Snapshot = active.SnapshotID
			}
		}
		if uuid.Validate(ref.Snapshot) != nil {
			return domain.Invalid("Invalid Agent snapshot.")
		}
		n, err := q.CopyWorkflowBinding(ctx, sqlc.CopyWorkflowBindingParams{Tenant: s.Tenant, App: s.App, Binding: b.BindingID, SourceWorkflow: src.ID.String(), SourceVersion: src.Version, Destination: dst.ID.String(), Snapshot: ref.Snapshot})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDraftStale
		}
	}
	return nil
}
