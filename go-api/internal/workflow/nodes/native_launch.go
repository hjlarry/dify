package nodes

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// CallRuntime registers only already resolved app and node sessions.
type CallRuntime interface {
	LaunchCalls(context.Context, NativeRequest, *domain.TemporaryPlan, []engine.File) (*domain.CallLaunch, domain.AgentLayer, map[string]string, error)
	BindCalls(context.Context, *domain.CallLaunch, string) error
	CloseCalls(context.Context, *domain.CallLaunch, engine.Fields)
}

func callMentions(base func(string, string) string, names map[string]string) func(string, string) string {
	return func(kind, id string) string {
		if kind == "agent" {
			if name := names[id]; name != "" {
				return name + " (call_agent selector=" + id + ")"
			}
			return "[Unavailable Call Agent]"
		}
		if base != nil {
			return base(kind, id)
		}
		return ""
	}
}

func (rt NativeRuntime) Create(ctx context.Context, req domain.AgentRunRequest) (domain.AgentRun, error) {
	run, err := rt.Backend.Create(ctx, req)
	if err == nil && req.Launch != nil {
		if err = rt.Calls.BindCalls(ctx, req.Launch, run.ID); err != nil {
			return domain.AgentRun{}, domain.ErrAgentConflict
		}
	}
	return run, err
}

func (rt NativeRuntime) execute(ctx context.Context, req domain.AgentRunRequest, r *NativeRequest, a *nativeActivity, log engine.Fields, out *engine.Result) (domain.AgentEvent, string, error) {
	if req.Launch != nil {
		r.saved = nil
		defer func() { rt.Calls.CloseCalls(ctx, req.Launch, r.saved) }()
	}
	run, err := rt.Create(ctx, req)
	if err != nil {
		return domain.AgentEvent{}, "", err
	}
	// Builder displays the first accepted request, even after output retries.
	if rt.InvokeFrom == "debugger" && r.Attempt == 0 && len(r.Context.Truncations) > 0 {
		log["input_text_truncations"] = r.Context.Truncations
		out.ExceptionMetadata = engine.Fields{"agent_log": engine.Fields{"input_text_truncations": r.Context.Truncations}}
	}
	event, err := rt.consume(ctx, r, run, a, log, out)
	return event, run.ID, err
}
