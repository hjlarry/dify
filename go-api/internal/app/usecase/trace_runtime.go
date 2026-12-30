package usecase

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var _ run.ApplicationTracer = (*Service)(nil)

func traceOrigin(owner run.RunOwner, kind, source, session string) domain.TraceOrigin {
	return domain.TraceOrigin{Tenant: owner.Tenant, App: owner.App, Workflow: owner.Workflow, Kind: kind, Source: source, Session: cmp.Or(session, owner.Conversation, source)}
}

// Keep tracing failures out of the business result. Neither the underlying
// errors nor Agent requests are safe to include in diagnostic logs.
func traceFailure(stage string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("application trace capture failed", "stage", stage)
	}
}

func (s *Service) FreezeWorkflow(ctx context.Context, e run.Execution) {
	_, err := s.Apps.FreezeTrace(ctx, traceOrigin(e.Owner, "workflow", e.Owner.Run, e.TraceSession))
	traceFailure("workflow_start", err)
}

func (s *Service) PrepareAgent(ctx context.Context, scope run.AgentScope, agent, session string, attempt int) *run.ApplicationTrace {
	if scope.ToolInvocation != "" {
		return nil
	}
	a := domain.TraceAttempt{Agent: agent}
	kind, source := "message", scope.Message
	if scope.AppAgent == "" {
		a.Node, a.Attempt = scope.Execution, int32(attempt)
		kind, source = "workflow", scope.Owner.Run
		if source == "" {
			kind, source = "node", scope.Execution
		}
	}
	snap, err := s.Apps.FreezeTrace(ctx, traceOrigin(scope.Owner, kind, source, session))
	if err != nil || !snap.Agent {
		traceFailure("agent_start", err)
		return nil
	}
	return s.traceInvocation(ctx, scope.Owner.Tenant, snap.Ref.ID, a)
}

func (s *Service) traceInvocation(ctx context.Context, tenant, id string, a domain.TraceAttempt) *run.ApplicationTrace {
	snap, v, err := s.Apps.OpenTraceInvocation(ctx, tenant, id, a)
	if err != nil || v.ID == "" {
		traceFailure("agent_invocation", err)
		return nil
	}
	return &run.ApplicationTrace{Version: 1, Run: snap.Ref.ID, Invocation: v.ID, Trace: snap.TraceID, Parent: v.Span, Session: snap.Session, Content: snap.Content, Sampled: true}
}

func (s *Service) CompleteMessage(ctx context.Context, o run.RunOwner, message, outcome, answer string) {
	s.completeTrace(ctx, traceOrigin(o, "message", message, ""), outcome, answer)
}

func (s *Service) CompleteWorkflow(ctx context.Context, o run.RunOwner) {
	s.completeTrace(ctx, traceOrigin(o, "workflow", o.Run, ""), "", "")
}

func (s *Service) CompletePreview(ctx context.Context, o run.RunOwner, execution string) {
	s.completeTrace(ctx, traceOrigin(o, "node", execution, ""), "", "")
}

func (s *Service) completeTrace(ctx context.Context, origin domain.TraceOrigin, outcome, answer string) {
	snap, err := s.Apps.FrozenTrace(ctx, origin)
	if errors.Is(err, domain.ErrTraceRunMissing) {
		return
	}
	if err == nil && (snap.State == "collecting" || snap.State == "ready" || snap.State == "retrying") {
		var tree domain.TraceTree
		tree, _, err = readTerminal(ctx, s.Apps, snap, terminalCheck{now: time.Now().UTC(), direct: true, outcome: outcome, answer: answer})
		if err == nil && len(tree.Spans) > 0 {
			err = s.Apps.StoreTraceTerminal(ctx, snap, tree, "")
		}
	}
	traceFailure("terminal", err)
}

func (s *Service) BindCallTrace(ctx context.Context, p run.CallParent, tracing *run.ApplicationTrace) {
	traceFailure("bind_parent", s.Apps.BindCallTrace(ctx, p, tracing))
}

func (s *Service) PrepareChildTrace(ctx context.Context, w run.CallWork) *run.ApplicationTrace {
	id, parent, err := s.Apps.BoundTraceCall(ctx, w)
	if err != nil || id == "" {
		traceFailure("delegation", err)
		return nil
	}
	return s.traceInvocation(ctx, w.Parent.Tenant, id, domain.TraceAttempt{Agent: w.Record.Target.ID, Call: w.ID, Parent: parent})
}
