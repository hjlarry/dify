package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Store) AgentCallSource(ctx context.Context, sc domain.Scope, node string) (domain.CallSource, error) {
	var out domain.CallSource
	if node == "" {
		err := s.editAgent(ctx, sc, func(e agentEditor) error {
			state, err := e.composer(ctx)
			out = domain.CallSource{Parent: sc.Agent, Composer: state.config}
			return err
		})
		return out, err
	}
	row, err := sqlc.New(s.Pool).NodeComposerSource(ctx, sqlc.NodeComposerSourceParams{Tenant: sc.Tenant, App: sc.App, Node: node})
	if err != nil {
		return out, missing(err, domain.ErrMissing)
	}
	if row.Workflow == "" {
		return out, domain.ComposerParameterError("Draft workflow not found")
	}
	if row.Binding == "" {
		return out, nil
	}
	if row.Agent == "" || row.Config == "" {
		return out, domain.ErrAgentVersion
	}
	out.Parent = row.Agent
	out.Composer, err = domain.StoredComposer(row.Config)
	return out, err
}

func (s *Store) CallCandidatePage(ctx context.Context, tenant, parent string, f domain.Filter) (domain.View, error) {
	rows, err := sqlc.New(s.Pool).CallCandidatePage(ctx, sqlc.CallCandidatePageParams{Tenant: tenant, Parent: parent, Unrestricted: f.Unrestricted, Kind: f.CallKind, AllowExternal: f.AllowExternalCalls,
		Permitted: f.Permitted, Keyword: f.Search, SkipRows: int32((f.Page - 1) * f.Limit), Amount: int32(f.Limit + 1)})
	if err != nil {
		return nil, domain.ErrCallCatalog
	}
	n := min(len(rows), f.Limit)
	items := make([]domain.View, 0, n)
	for _, row := range rows[:n] {
		items = append(items, domain.View{"target": domain.CallIdentity(row.Kind, row.ID), "name": row.Name, "version_id": row.VersionID})
	}
	return domain.View{"items": items, "has_more": len(rows) > f.Limit, "can_connect_external": f.ManageExternal}, nil
}

func (s *Store) CallObservations(ctx context.Context, tenant string, ids []string, card bool) (map[string]domain.CallObservation, error) {
	return callObservations(ctx, sqlc.New(s.Pool), tenant, ids, card)
}

func callObservations(ctx context.Context, q *sqlc.Queries, tenant string, ids []string, card bool) (map[string]domain.CallObservation, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.PublicationTargets(ctx, sqlc.PublicationTargetsParams{Tenant: tenant, Targets: ids, WithCard: card})
	if err != nil {
		return nil, domain.ErrCallCatalog
	}
	obs := make(map[string]domain.CallObservation, len(ids))
	for _, id := range ids {
		obs[id] = domain.CallObservation{Reason: "deleted"}
	}
	for _, row := range rows {
		o := domain.CallObservation{Kind: row.Kind, Name: row.Name, Reason: row.Reason}
		if row.Reason == "check_incomplete" {
			o.Name = ""
		}
		if row.Reason == "" {
			o.Version = row.VersionID
			if row.Kind == "external" {
				o.Card = run.ExternalCallCard(row.Name, row.VersionID, row.AgentCard)
				if o.Card == nil {
					o.Reason = "check_incomplete"
				}
				obs[row.ID] = o
				continue
			}
			c, err := domain.StoredComposer(row.Config)
			if err != nil {
				o.Reason = "check_incomplete"
			} else if card {
				o.Card = c.CallCard(row.Name, row.Summary, row.VersionID, row.Version, row.Skills)
			}
		}
		obs[row.ID] = o
	}
	return obs, nil
}
