package workflow

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) ChildAccess(ctx context.Context, tenant, app, conversation string, id domain.ChildIdentity) (*domain.ChildAccess, error) {
	w, participant, err := s.Runs.ChildCallback(ctx, tenant, app, conversation, id)
	if err != nil {
		return nil, err
	}
	v, err := s.selectCall(ctx, w.Parent, w.Record.Target, w.Record.Snapshot, w.Record.Materials)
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
