package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentSessionStore interface {
	BindAgent(ctx context.Context, scope domain.AgentScope, allocated *domain.AgentProvision) (domain.AgentSession, domain.AgentTarget, error)
	Save(ctx context.Context, session domain.AgentSession, snapshot map[string]any) (domain.AgentSession, error)
}

type AgentSessions struct {
	AgentSessionStore
	Allocator   domain.AgentAllocator
	Reauthorize func(context.Context) error
}

func (a AgentSessions) Open(ctx context.Context, scope domain.AgentScope) (domain.AgentSession, error) {
	if a.AgentSessionStore == nil {
		return domain.AgentSession{}, domain.ErrAgentBinding
	}
	session, target, err := a.BindAgent(ctx, scope, nil)
	if err != nil || session.Participant != "" {
		return session, err
	}
	if a.Allocator == nil || target.Agent == "" {
		return domain.AgentSession{}, domain.ErrAgentUnavailable
	}
	req := domain.AllocateAgentBinding{Tenant: scope.Owner.Tenant, Agent: target.Agent, Binding: uuid.NewString(), Workspace: target.Workspace, HomeRef: target.HomeRef, Existing: target.Existing}
	if req.Workspace == "" {
		req.Workspace = uuid.NewString()
	}
	allocation, err := a.Allocator.Allocate(ctx, req)
	if err != nil {
		return domain.AgentSession{}, err
	}
	if a.Reauthorize != nil {
		err = a.Reauthorize(ctx)
	}
	if err == nil {
		session, _, err = a.BindAgent(ctx, scope, &domain.AgentProvision{Target: target, Request: req, Allocation: allocation})
	}
	// An uncertain commit may already own these resources. Never tear them
	// down until the database can authoritatively resolve the outcome.
	if !errors.Is(err, domain.ErrAgentCommit) && (err != nil || session.Participant != req.Binding) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if releaseErr := a.Allocator.Destroy(cleanup, allocation, req.Existing == ""); releaseErr != nil {
			return domain.AgentSession{}, errors.Join(err, releaseErr)
		}
	}
	return session, err
}
