package repo

import (
	"context"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// readWorkflowAgents runs in the same read snapshot as the graph. Nodes
// sharing an Agent and version share one package, in first appearance order.
func readWorkflowAgents(ctx context.Context, q *sqlc.Queries, sc domain.Scope, w sqlc.Workflow, doc *domain.Document, resources *domain.AppPackageSource) error {
	if err := portableExternalBindings(ctx, q, sc, w, doc.Workflow); err != nil {
		return err
	}
	nodes := doc.Workflow.AgentNodes()
	if len(nodes) == 0 {
		return nil
	}
	ids := make([]string, len(nodes))
	for i, node := range nodes {
		ids[i] = node.ID
	}
	rows, err := q.WorkflowPackageAgents(ctx, sqlc.WorkflowPackageAgentsParams{Tenant: sc.Tenant, App: sc.App, Workflow: w.ID.String(), Version: w.Version, Nodes: ids})
	if err != nil {
		return err
	}
	bindings := map[string]sqlc.WorkflowPackageAgentsRow{}
	for _, row := range rows {
		bindings[row.NodeID] = row
	}
	if len(bindings) != len(nodes) {
		return domain.Invalid("Workflow Agent bindings are missing or invalid.")
	}
	doc.Agents = map[string]any{}
	refs := map[[2]string]string{}
	for _, n := range nodes {
		b, ok := bindings[n.ID]
		if !ok {
			return domain.Invalid("Workflow Agent binding is missing.")
		}
		if doc.PreserveRoster && b.BindingType == "roster_agent" {
			if err = n.CopyRosterBinding(b.AgentID, b.NodeJobConfig); err != nil {
				return err
			}
			continue
		}
		key := [2]string{b.AgentID, b.SnapshotID}
		ref := refs[key]
		if ref == "" {
			ref = "agent_" + strconv.Itoa(len(refs)+1)
			refs[key] = ref
			src := domain.AgentExportSource{}
			src.Metadata = domain.AgentMetadata{Metadata: domain.Metadata{Name: b.Name, Description: b.Description, Icon: b.Icon, IconType: b.IconType, IconBackground: b.IconBackground}, Role: b.Role}
			src.Soul = b.ConfigSnapshot
			sc.Agent = b.AgentID
			if err = loadAgentResources(ctx, q, sc, b.SnapshotID, false, resources != nil, &src); err != nil {
				return err
			}
			if resources != nil {
				resources.Agents = append(resources.Agents, domain.WorkflowAgentSource{Ref: ref, AgentPackageSource: src.AgentPackageSource})
			} else {
				pkg, err := src.Portable(nil)
				if err != nil {
					return err
				}
				doc.Agents[ref] = pkg
			}
		}
		if err = n.ExportBinding(b.BindingType, ref, b.NodeJobConfig); err != nil {
			return err
		}
	}
	return nil
}
