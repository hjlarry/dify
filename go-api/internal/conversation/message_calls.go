package conversation

import (
	"context"
	"time"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) directHandoffs(ctx context.Context, c domain.Caller, conversation string, ids []string) (map[string][]run.CallExchange, error) {
	if c.Mode != "agent" || c.Role != "account" && c.Origin != "web-app" || len(ids) == 0 {
		return nil, nil
	}
	turns, err := s.Workflows.Runs.MessageCalls(ctx, c.Principal, conversation, ids)
	if err != nil {
		return nil, err
	}
	icons := map[string]*run.CallTargetIcon{}
	for _, calls := range turns {
		for i := range calls {
			target := calls[i].Target
			if calls[i].TargetIcon == nil {
				continue
			}
			if _, ok := icons[target]; !ok {
				icons[target] = s.Workflows.PublicCallIcon(ctx, c.Tenant, calls[i].TargetIcon)
			}
			calls[i].TargetIcon = icons[target]
		}
	}
	return turns, nil
}

func applyHandoff(view object, calls []run.CallExchange, status string, failure *string, metadata string) {
	if len(calls) > 0 {
		view["agent_calls"] = calls
	}
	_, view["error"] = app.AgentMessageOutcome(status, failure, metadata)
}

// Refresh on tool boundaries and completion even during a burst of tokens.
// A transient ledger read failure must not terminate the parent generation.
func (a *agentStream) notifyCalls(ctx context.Context, e run.AgentEvent) error {
	kind, _ := e.Data["event_kind"].(string)
	now := time.Now()
	if !e.Terminal() && kind != "function_tool_call" && kind != "function_tool_result" && now.Before(a.nextRefresh) {
		return nil
	}
	a.nextRefresh = now.Add(250 * time.Millisecond)
	wf := a.service.Workflows
	changes, err := wf.Runs.MessageCallChanges(ctx, a.turn.Principal, a.turn.Conversation, a.turn.Message, a.calls)
	if err != nil {
		return ctx.Err()
	}
	if a.calls == nil {
		a.calls = make(map[string]run.CallCursor)
	}
	for _, change := range changes {
		change.TargetIcon = wf.PublicCallIcon(ctx, a.turn.Tenant, change.TargetIcon)
		frame := usecase.Frame(a.turn, "agent_call", object{"data": change})
		delete(frame, "id")
		if err = usecase.Send(a.send, frame); err != nil {
			return err
		}
		a.calls[change.ID] = run.CallCursor{Summary: change.CallLogSummary, Next: change.Next}
	}
	return nil
}
