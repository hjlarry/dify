package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type Service struct {
	Store     repo.Store
	Workflows *workflow.Service
}

func (s *Service) Chatflow(ctx context.Context, r domain.Request) (domain.Turn, error) {
	if r.Mode != "advanced-chat" || s.Workflows == nil {
		return domain.Turn{}, domain.ErrInvalid
	}
	t, _, err := s.Store.Prepare(ctx, r)
	if err != nil {
		return domain.Turn{}, err
	}
	e, err := s.Workflows.Build(ctx, workflow.Request{
		Target: run.Target{Principal: r.Principal, Workflow: r.Workflow, Draft: r.Origin == "debugger"},
		Origin: r.Origin, Session: r.Session, Conversation: t.Conversation, Message: t.Message, Task: t.Task, Round: t.Round,
		Inputs: r.Inputs, Files: r.Files, Query: t.Query, Trace: r.Trace, TraceSession: r.TraceSession,
	})
	if err != nil {
		return domain.Turn{}, err
	}
	if err = t.BindExecution(e); err != nil {
		return domain.Turn{}, err
	}
	a := s.Workflows.Admission
	a.Store = s.Workflows.Runs.WithMessage(func(ctx context.Context, q *sqlc.Queries) error { return repo.Begin(ctx, q, &t) })
	if err = a.Schedule(ctx, e); err != nil {
		return domain.Turn{}, err
	}
	return t, nil
}
