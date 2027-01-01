package workflow

import (
	"context"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) callPolicy() usecase.CallPolicy {
	return usecase.CallPolicy{Store: s.Runs, Enterprise: s.Providers.Auth.Enterprise, RBAC: s.Providers.Auth.Config.RBACEnabled, ExternalEnabled: s.Providers.Auth.Config.ExternalAgents.Enabled}
}

func (s *Service) registerCalls(ctx context.Context, r nodes.NativeRequest, plan *domain.TemporaryPlan, files []engine.File) (domain.CallParent, error) {
	var p domain.CallParent
	if s.Providers == nil || s.Providers.Auth == nil || s.Providers.Auth.Config.SecretKey == "" || r.Soul.Temporary != (plan != nil) {
		return p, domain.ErrCallUnavailable
	}
	session := r.Session
	var err error
	var uploads []string
	for _, f := range files {
		if f.TransferMethod == "local_file" {
			uploads = append(uploads, f.RelatedID())
		}
	}
	if child := r.Child; child != nil {
		p.ID, p.Tenant = child.ID, child.Parent.Tenant
		p.Config, err = domain.NewCallConfig(session.SnapshotID, r.Soul, "", uploads)
	} else {
		uploads = append(uploads, r.Resources.Uploads...)
		p, err = domain.NewCallParent(session, r.Soul, r.InvokeFrom, r.Attempt, uploads)
	}
	if err != nil {
		return domain.CallParent{}, err
	}
	if plan != nil {
		p.Config.Capture, err = adapter.SealTemporaryPlan(s.Providers.Auth.Config.SecretKey, p.Tenant, p.ID, *plan)
		if err != nil {
			return domain.CallParent{}, err
		}
	}
	if r.Child != nil {
		return s.Runs.RegisterChildParent(ctx, *r.Child, session.Scope.Owner.App, p.Config)
	}
	timeout := time.Hour
	if p.Surface == "workflow" && s.MaxTime > 0 {
		timeout = s.MaxTime
	}
	return s.Runs.RegisterCallParent(ctx, p, timeout)
}

// LaunchCalls publishes only authorized descriptions. Admission and dispatch
// both check the actor and the target again against the saved allowlist.
func (s *Service) LaunchCalls(ctx context.Context, r nodes.NativeRequest, plan *domain.TemporaryPlan, files []engine.File) (*domain.CallLaunch, domain.AgentLayer, map[string]string, error) {
	p, err := s.registerCalls(ctx, r, plan, files)
	if err != nil {
		return nil, domain.AgentLayer{}, nil, err
	}
	if tracer := s.Admission.Tracing; tracer != nil {
		tracer.BindCallTrace(ctx, p, r.Tracing)
	}
	launch := &domain.CallLaunch{Parent: p}
	capability, err := domain.CallCapability(s.Providers.Auth.Config.SecretKey, p.ID)
	if err != nil {
		s.CloseCalls(ctx, launch, nil)
		return nil, domain.AgentLayer{}, nil, err
	}
	policy := s.callPolicy()
	var releases []domain.CallRelease
	if actor, err := policy.Parent(ctx, p); err == nil {
		for _, t := range p.Config.Targets {
			if release, err := policy.Resolve(ctx, p, actor, t, ""); err == nil {
				releases = append(releases, release)
			}
		}
	}
	layer, names := domain.CallLayer(capability, p.Config.Temporary, releases)
	return launch, layer, names, nil
}

func (s *Service) BindCalls(ctx context.Context, l *domain.CallLaunch, run string) error {
	p, err := s.Runs.BindCallRun(ctx, l.Parent.ID, run)
	if err == nil {
		l.Parent, l.Native = p, run
	}
	return err
}

// CloseCalls runs after every attempt, including failed submissions and
// disconnected clients. Only the persisted snapshot may acknowledge results.
func (s *Service) CloseCalls(ctx context.Context, l *domain.CallLaunch, saved engine.Fields) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if saved != nil && l.Native != "" {
		if err := s.Runs.AckCallSnapshot(cleanup, l.Parent, l.Native, saved); err != nil {
			slog.Warn("Agent result acknowledgement failed", "launch", l.Parent.ID)
		}
	}
	if err := s.Runs.CloseCallParent(cleanup, l.Parent); err != nil {
		slog.Warn("Agent call cleanup failed", "launch", l.Parent.ID)
	}
}
