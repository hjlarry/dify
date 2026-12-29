package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func incompleteCalls() domain.CallChecklist {
	return domain.CallChecklist{{Findings: []domain.CallFinding{{Reason: "check_incomplete"}}}}
}

func (s *Store) WorkflowCallChecklist(ctx context.Context, sc domain.Scope) (domain.CallChecklist, error) {
	var out domain.CallChecklist
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, a sqlc.LockAppRow) error {
		if !workflowApp(a.Mode) {
			return domain.ErrMissing
		}
		w, err := draftForUpdate(ctx, q, sc)
		if err != nil {
			return err
		}
		if !w.ID.Valid {
			return domain.ErrChecklistDraft
		}
		graph, err := domain.InspectGraph([]byte(w.Graph), true)
		if err != nil {
			out = incompleteCalls()
			return nil
		}
		if len(graph.Native) == 0 {
			return nil
		}
		bindings, err := readBindings(ctx, q, sc, w)
		if err != nil {
			return err
		}
		out = workflowCalls(ctx, q, sc, w, graph, bindings, false)
		return nil
	})
	return out, err
}

// Check only the direct references of each exact configuration. Inline
// nodes use the workflow pin, while roster nodes follow the current release.
func workflowCalls(ctx context.Context, q *sqlc.Queries, sc domain.Scope, w sqlc.Workflow, graph domain.Graph, bindings map[string]sqlc.WorkflowAgentBindingsRow, publishing bool) domain.CallChecklist {
	nodes := slices.Clone(graph.Native)
	slices.Sort(nodes)
	var ids []string
	for _, node := range nodes {
		if id := bindings[node].AgentID; id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 && len(bindings) == 0 {
		return nil
	}
	owners, err := q.WorkflowCallOwners(ctx, sqlc.WorkflowCallOwnersParams{Tenant: sc.Tenant, Ids: ids})
	if err != nil {
		return incompleteCalls()
	}
	byID := map[string]sqlc.WorkflowCallOwnersRow{}
	for _, owner := range owners {
		byID[owner.ID] = owner
	}
	type check struct {
		source domain.CallReport
		config domain.AgentComposer
	}
	var checks []check
	var out domain.CallChecklist
	targets := map[string]bool{}
	for _, id := range nodes {
		b, ok := bindings[id]
		if !ok {
			continue
		}
		owner := byID[b.AgentID]
		source := domain.CallReport{Source: b.AgentID, Node: id, Title: graph.NodeTitle(id), Name: owner.Name, Maintainer: owner.Maintainer, Inline: b.BindingType == "inline_agent"}
		var v sqlc.ResolveGraphAgentRow
		reason := ""
		if owner.Status != "active" {
			reason = "deleted"
		} else {
			ref := domain.AgentReference{Kind: b.BindingType, Agent: b.AgentID, Snapshot: b.SnapshotID}
			v, err = resolveAgent(ctx, q, sc, w.ID.String(), id, ref)
			if errors.Is(err, pgx.ErrNoRows) {
				reason = "unpublished"
			} else if err != nil {
				return incompleteCalls()
			}
		}
		if reason != "" {
			if source.Inline {
				reason = "check_incomplete"
			} else {
				// Publication emits the normal unavailable roster binding error.
				if publishing {
					continue
				}
				source.RosterIssue = true
				source.Name, source.Maintainer = "", ""
			}
		} else {
			source.SourceVersion = v.SnapshotID
			c, err := domain.StoredComposer(v.ConfigSnapshot)
			if err == nil {
				for _, target := range c.CallTargets(b.AgentID) {
					targets[target] = true
				}
				checks = append(checks, check{source, c})
				continue
			}
			reason = "check_incomplete"
		}
		source.Findings = []domain.CallFinding{{Reason: reason}}
		out = append(out, source)
	}
	ids = ids[:0]
	for id := range targets {
		ids = append(ids, id)
	}
	observations, _ := callObservations(ctx, q, sc.Tenant, ids, false)
	for _, item := range checks {
		report := item.source
		report.Findings = item.config.CallFindings(report.Source, observations)
		if len(report.Findings) > 0 {
			out = append(out, report)
		}
	}
	return out
}

func (s *Store) WorkflowAgentConfigurations(ctx context.Context, sc domain.Scope) (map[string]domain.AgentComposer, error) {
	rows, err := sqlc.New(s.Pool).WorkflowAgentConfigurations(ctx, sqlc.WorkflowAgentConfigurationsParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil {
		return nil, err
	}
	configs := map[string]domain.AgentComposer{}
	for _, row := range rows {
		c, err := domain.StoredComposer(row.ConfigSnapshot)
		// A malformed source is reported with its node by the locked call check.
		if err == nil && len(c.Config.Tools.Dify) > 0 {
			configs[row.VersionID] = c
		}
	}
	return configs, nil
}
