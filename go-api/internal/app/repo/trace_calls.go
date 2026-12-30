package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Store) BindCallTrace(ctx context.Context, p run.CallParent, tracing *run.ApplicationTrace) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		scope, err := q.TraceCallScope(ctx, sqlc.TraceCallScopeParams{Launch: p.ID, Root: p.Root, Agent: p.Agent, Tenant: p.Tenant, App: p.App})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		enabled, content := scope.Enabled, scope.Content
		if !scope.Nested && scope.TraceRun == "" {
			policy := domain.ReadTracePolicy(scope.Policy)
			enabled = policy.Enabled && policy.CaptureAgent
			content = enabled && policy.CaptureContent
		}
		set := sqlc.FreezeCallTraceParams{Launch: p.ID, Tenant: p.Tenant, Enabled: &enabled, Content: &content}
		if tracing != nil && tracing.Run != "" && tracing.Run == scope.TraceRun {
			invocation, err := frozenInvocation(ctx, q, tracing.Run, tracing.Invocation)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err == nil && invocation.Agent == p.Agent && invocation.Span == tracing.Parent && invocation.Call == scope.ParentCall {
				set.TraceRun, set.Invocation = tracing.Run, tracing.Invocation
			}
		}
		return q.FreezeCallTrace(ctx, set)
	})
}

func (s *Store) BoundTraceCall(ctx context.Context, w run.CallWork) (string, string, error) {
	p := w.Parent
	binding, err := sqlc.New(s.Pool).BoundTraceCall(ctx, sqlc.BoundTraceCallParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, CallID: w.ID, Token: w.Token, Target: w.Record.Target.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return binding.TraceRun, binding.Invocation, err
}
