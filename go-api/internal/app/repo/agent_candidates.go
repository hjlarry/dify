package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ComposerChoices(ctx context.Context, sc domain.Scope, node string) (domain.ComposerCandidates, error) {
	out := domain.ComposerCandidates{Node: node}
	if node == "" {
		source, err := s.AgentCallSource(ctx, sc, "")
		if errors.Is(err, domain.ErrAgentMissing) {
			return out, nil
		}
		out.Composer = source.Composer
		return out, err
	}
	// Read the graph, binding generations, and only this author's variable
	// names and types from a single snapshot. Do not create a draft on read.
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		w, err := q.CandidateWorkflow(ctx, sqlc.CandidateWorkflowParams{Tenant: sc.Tenant, App: sc.App})
		if err != nil {
			return missing(err, domain.ErrMissing)
		}
		if w.Workflow == "" {
			return nil
		}
		out.Graph, err = domain.InspectGraph([]byte(w.Graph), true)
		if err != nil {
			return err
		}
		upstream := out.Graph.UpstreamNodes(node)
		jobs, err := q.CandidateNodeJobs(ctx, sqlc.CandidateNodeJobsParams{Tenant: sc.Tenant, App: sc.App, Workflow: w.Workflow, Node: node, Nodes: append(upstream, node)})
		if err != nil {
			return err
		}
		out.Jobs = map[string]map[string]any{}
		// An unreadable legacy job falls back to draft variable names. An
		// unreadable Soul leaves the other categories available to the editor.
		for _, row := range jobs {
			if job, err := domain.StoredNodeJob(row.NodeJobConfig); err == nil {
				out.Jobs[row.NodeID] = job
			}
			if row.NodeID == node && row.Config != "" {
				if config, err := domain.StoredComposer(row.Config); err == nil {
					out.Composer = config
				}
			}
		}
		variables, err := q.CandidateDraftVariables(ctx, sqlc.CandidateDraftVariablesParams{App: sc.App, Account: sc.Account, Nodes: append(upstream, "sys")})
		if err != nil {
			return err
		}
		out.Variables = map[string][]domain.CandidateVariable{}
		for _, row := range variables {
			out.Variables[row.NodeID] = append(out.Variables[row.NodeID], domain.CandidateVariable{Name: row.Name, Type: row.ValueType})
		}
		return nil
	})
	return out, err
}
