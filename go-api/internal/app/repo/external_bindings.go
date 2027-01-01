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

func graphAgent(ctx context.Context, q *sqlc.Queries, sc domain.Scope, id string) (sqlc.ExternalWorkflowAgentRow, error) {
	if uuid.Validate(id) != nil {
		return sqlc.ExternalWorkflowAgentRow{}, pgx.ErrNoRows
	}
	return q.ExternalWorkflowAgent(ctx, sqlc.ExternalWorkflowAgentParams{Tenant: sc.Tenant, Agent: id})
}

// Epochs are issued by the persisted identity transition. Canvas data may
// contain a stale epoch from a previous save or another workspace.
func saveExternalBinding(ctx context.Context, q *sqlc.Queries, sc domain.Scope, w sqlc.Workflow, n domain.PortableAgentNode, prior sqlc.WorkflowAgentBindingsRow) (string, error) {
	b, err := n.ExternalBinding()
	if err != nil {
		return "", err
	}
	job, err := domain.ParseExternalJob(n.Data)
	if err != nil {
		return "", err
	}
	agent, err := graphAgent(ctx, q, sc, b.Agent)
	if errors.Is(err, pgx.ErrNoRows) {
		b.Agent, b.Epoch = "", ""
		if len(prior.OriginalReference) > 0 {
			if b.Original, err = domain.DecodeExternalReference(prior.OriginalReference); err != nil {
				return "", err
			}
		}
	} else if err != nil {
		return "", err
	} else {
		b.Original = &domain.ExternalReference{Version: 1, Workspace: sc.Tenant, Agent: b.Agent, Name: agent.Name}
		b.Epoch = prior.BindingEpoch
		if prior.AgentID != b.Agent || b.Epoch == "" || prior.SnapshotID != "" {
			epoch, err := uuid.NewV7()
			if err != nil {
				return "", err
			}
			b.Epoch = epoch.String()
		}
	}
	var reference []byte
	if b.Original != nil {
		reference, err = json.Marshal(b.Original)
		if err != nil {
			return "", err
		}
	}
	body, err := json.Marshal(job.Values)
	if err != nil {
		return "", err
	}
	count, err := q.PutExternalDraftBinding(ctx, sqlc.PutExternalDraftBindingParams{Tenant: sc.Tenant, App: sc.App, Account: sc.Account,
		Workflow: w.ID.String(), Node: n.ID, Agent: b.Agent, Epoch: b.Epoch, Reference: reference, Job: body})
	if err != nil {
		return "", err
	}
	if count != 1 {
		return "", domain.ErrForbidden
	}
	n.Data["agent_binding"] = b.Values()
	return b.Epoch, nil
}

func projectExternal(n domain.PortableAgentNode, row sqlc.WorkflowAgentBindingsRow) error {
	ref, err := domain.DecodeExternalReference(row.OriginalReference)
	if err != nil {
		return err
	}
	b := domain.ExternalBinding{Agent: row.AgentID, Epoch: row.BindingEpoch, Original: ref}
	n.Data["agent_binding"] = b.Values()
	return n.ProjectExternalJob(row.ExternalJobConfig)
}

func copyExternalBindings(ctx context.Context, q *sqlc.Queries, sc domain.Scope, g domain.Graph, src, dst sqlc.Workflow, bindings, previous map[string]sqlc.WorkflowAgentBindingsRow) error {
	for _, id := range g.External {
		b, exists := bindings[id]
		if !exists || b.SnapshotID != "" || b.BindingType != "roster_agent" {
			return domain.Invalid("External Agent binding is missing.")
		}
		if dst.Version == "draft" {
			node := g.ExternalNode(id)
			if err := projectExternal(node, b); err != nil {
				return err
			}
			if _, err := saveExternalBinding(ctx, q, sc, dst, node, previous[id]); err != nil {
				return err
			}
			continue
		}
		if err := g.CheckExternalNode(id, b.AgentID, b.BindingEpoch, b.ExternalJobConfig); err != nil {
			return err
		}
		agent, err := graphAgent(ctx, q, sc, b.AgentID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !agent.Enabled {
			return domain.Invalid("The selected External Agent is unavailable.")
		}
		if err != nil {
			return err
		}
		count, err := q.CopyWorkflowBinding(ctx, sqlc.CopyWorkflowBindingParams{Tenant: sc.Tenant, App: sc.App, Binding: b.BindingID, SourceWorkflow: src.ID.String(), SourceVersion: src.Version, Destination: dst.ID.String()})
		if err != nil {
			return err
		}
		if count != 1 {
			return domain.ErrDraftStale
		}
	}
	return nil
}

func (s *Store) RebindExternal(ctx context.Context, sc domain.Scope, node string, in domain.ExternalRebind) (domain.View, error) {
	var result domain.View
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		draft, err := draftForUpdate(ctx, q, sc)
		if err != nil {
			return err
		}
		if !draft.ID.Valid {
			return domain.ErrNoDraft
		}
		hash, err := domain.GraphHash([]byte(draft.Graph))
		if err != nil {
			return err
		}
		if hash != in.Hash {
			return domain.ErrExternalConflict
		}
		if _, err = graphAgent(ctx, q, sc, in.Target); err != nil {
			return externalNotFound(err)
		}
		graph, err := domain.InspectGraph([]byte(draft.Graph), true)
		if err != nil {
			return err
		}
		bindings, err := readBindings(ctx, q, sc, draft)
		if err != nil {
			return err
		}
		for _, id := range graph.External {
			if row, ok := bindings[id]; ok {
				if err = projectExternal(graph.ExternalNode(id), row); err != nil {
					return err
				}
			}
		}
		nodes, err := graph.MatchingExternal(node, in.Matching)
		if err != nil {
			return err
		}
		epochs := map[string]string{}
		for _, id := range nodes {
			n := graph.ExternalNode(id)
			n.Data["agent_binding"] = map[string]any{"binding_type": "roster_agent", "agent_id": in.Target}
			epoch, err := saveExternalBinding(ctx, q, sc, draft, n, bindings[id])
			if err != nil {
				return err
			}
			epochs[id] = epoch
		}
		next := draft
		if next.Graph, err = graph.GraphJSON(); err != nil {
			return err
		}
		saved, err := writeDraft(ctx, q, sc, draft, next)
		if err != nil {
			return err
		}
		change, err := changed(saved)
		if err != nil {
			return err
		}
		result = domain.View{"workflow_id": change.ID, "hash": change.Hash, "node_ids": nodes, "binding_epochs": epochs}
		return nil
	})
	return result, err
}

// Export only the authoring settings and original workspace identity.
func portableExternalBindings(ctx context.Context, q *sqlc.Queries, sc domain.Scope, w sqlc.Workflow, doc *domain.WorkflowDocument) error {
	nodes := doc.ExternalNodes()
	if len(nodes) == 0 {
		return nil
	}
	rows, err := q.PortableExternalJobs(ctx, sqlc.PortableExternalJobsParams{Tenant: sc.Tenant, App: sc.App, Workflow: w.ID.String(), Version: w.Version})
	if err != nil {
		return err
	}
	byID := map[string]sqlc.PortableExternalJobsRow{}
	for _, r := range rows {
		byID[r.NodeID] = r
	}
	for _, n := range nodes {
		r := byID[n.ID]
		original, err := domain.DecodeExternalReference(r.OriginalReference)
		if err != nil {
			return err
		}
		if len(r.ExternalJobConfig) != 0 {
			if err = n.ProjectExternalJob(r.ExternalJobConfig); err != nil {
				return err
			}
		}
		if err = n.MakeExternalPortable(original); err != nil {
			return err
		}
	}
	return nil
}
