package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

type CallCatalogQuery struct {
	Node, Action, Target string
	Filter               domain.Filter
}

func (s *Service) CallCatalog(ctx context.Context, sc domain.Scope, q CallCatalogQuery) (domain.View, error) {
	source, err := s.Apps.AgentCallSource(ctx, sc, q.Node)
	if err != nil {
		return nil, err
	}
	f := q.Filter
	if q.Action == "references" && len(source.Composer.Config.Calls) == 0 {
		return source.References(nil, nil), nil
	}
	if _, err = s.AgentVisibility(ctx, sc, &f); err != nil {
		if q.Action == "references" {
			return source.References(nil, nil), nil
		}
		return nil, domain.ErrCallCatalog
	}
	switch q.Action {
	case "references":
		ids := source.Composer.CallTargets(source.Parent)
		admitted := ids[:0]
		for _, id := range ids {
			if f.SeesAgent(id) {
				admitted = append(admitted, id)
			}
		}
		// A failed read preserves the reference list with unavailable states.
		obs, _ := s.Apps.CallObservations(ctx, sc.Tenant, admitted, false)
		return source.References(&f, obs), nil
	case "card":
		if q.Target == source.Parent || !f.SeesTarget(f.CallKind, q.Target) {
			return nil, domain.ErrCallCard
		}
		obs, err := s.Apps.CallObservations(ctx, sc.Tenant, []string{q.Target}, true)
		if err != nil {
			return nil, err
		}
		if obs[q.Target].Card == nil || obs[q.Target].Kind != f.CallKind {
			return nil, domain.ErrCallCard
		}
		if f.CallKind == "external" {
			return domain.View{"target": domain.CallIdentity(f.CallKind, q.Target), "card": obs[q.Target].Card, "can_edit": f.ManageExternal}, nil
		}
		target := domain.Scope{Tenant: sc.Tenant, Account: sc.Account, Agent: q.Target}
		edit := s.AgentAccess(ctx, target, "agent_edit", true)
		if edit != nil && edit != domain.ErrForbidden {
			return nil, domain.ErrCallCatalog
		}
		return domain.View{"target": domain.CallIdentity(f.CallKind, q.Target), "card": obs[q.Target].Card, "can_edit": edit == nil}, nil
	default:
		return s.Apps.CallCandidatePage(ctx, sc.Tenant, source.Parent, f)
	}
}
