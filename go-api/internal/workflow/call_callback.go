package workflow

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) ChildAccess(ctx context.Context, tenant, app, conversation string, id domain.ChildIdentity) (*domain.ChildAccess, error) {
	if id.Run == "" {
		return nil, domain.ErrCallUnavailable
	}
	return s.ChildContext(ctx, tenant, app, conversation, id, false)
}

func (s *Service) ChildContext(ctx context.Context, tenant, app, conversation string, id domain.ChildIdentity, report bool) (*domain.ChildAccess, error) {
	w, participant, err := s.Runs.ChildCallback(ctx, tenant, app, conversation, id, report)
	if err != nil {
		return nil, err
	}
	refs := w.Record.Materials
	if report {
		refs = nil
	}
	policy := s.callPolicy()
	policy.Historical = report
	v, err := s.selectCallWithPolicy(ctx, policy, w.Parent, w.Record.Target, w.Record.Snapshot, refs)
	if err != nil {
		return nil, err
	}
	a := &domain.ChildAccess{RootApp: v.rootApp, Work: w, Plan: v.plan, Files: v.files, Participant: participant}
	if v.plan != nil {
		a.Scope = w.TemporaryScope(v.plan.Snapshot)
		a.Soul, err = v.plan.Soul()
		if err != nil {
			return nil, err
		}
	} else {
		if v.release.App != app {
			return nil, domain.ErrCallUnavailable
		}
		a.Scope = w.ChildScope(app)
		a.Soul = v.release.Soul
	}
	return a, nil
}
