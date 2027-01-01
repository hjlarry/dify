package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type NativeRuntime struct {
	External          func(context.Context, domain.RunOwner, string, engine.Invocation) (engine.Result, error)
	Calls             CallRuntime
	Tracing           domain.ApplicationTracer
	TraceSession      string
	Standalone        bool
	Owner             domain.RunOwner
	InvokeFrom, Trace string
	Sessions          domain.AgentSessions
	Skills            domain.WorkspaceSkills
	Backend           domain.AgentBackend
	Models            ModelRuntime
	Resources         func(context.Context, engine.Invocation, domain.AgentSession, domain.AgentSoul) (NativeResources, error)
	File              NativeFile
	OutputFiles       NativeOutputFiles
}

func (rt NativeRuntime) LoadSkills(ctx context.Context, session domain.AgentSession, soul *domain.AgentSoul) error {
	return soul.LoadSkills(ctx, rt.Skills, domain.SkillSelection{Tenant: session.Scope.Owner.Tenant, Agent: session.Agent, Snapshot: session.SnapshotID, Draft: session.Scope.DraftKind != ""}, false)
}

func nativeError(err error) error {
	var failure *engine.NodeError
	if errors.As(err, &failure) || errors.Is(err, context.Canceled) {
		return err
	}
	switch {
	case errors.Is(err, domain.ErrAgentBinding):
		return &engine.NodeError{Type: "agent_not_available", Message: "Workflow Agent binding is not available."}
	case errors.Is(err, domain.ErrAgentRequest):
		return &engine.NodeError{Type: "agent_backend_validation_error", Message: "Invalid workflow Agent configuration."}
	case errors.Is(err, domain.ErrAgentInterrupted), errors.Is(err, domain.ErrAgentStream):
		return &engine.NodeError{Type: "agent_backend_stream_error", Message: "Agent backend stream ended without a valid terminal event.", Uncertain: true}
	case errors.Is(err, domain.ErrAgentConflict):
		return &engine.NodeError{Type: "agent_backend_http_error", Message: "Agent execution conflict.", Uncertain: true}
	case errors.Is(err, domain.ErrAgentUnavailable), errors.Is(err, context.DeadlineExceeded):
		return &engine.NodeError{Type: "agent_backend_transport_error", Message: "Workflow Agent backend is unavailable.", Uncertain: true}
	default:
		return &engine.NodeError{Type: "agent_workflow_node_runtime_error", Message: "Workflow Agent node execution failed."}
	}
}

// The published graph selects delivery and session policy. Only the scoped
// binding supplies a model, prompts, tools, and the backend workspace.
func NativeAgent(rt NativeRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		out := engine.Result{Inputs: engine.Fields{}, Metadata: engine.Fields{}, Process: engine.Fields{}}
		if in.Node.WaitType == domain.ExternalAgentWait {
			if rt.External == nil {
				return out, &engine.NodeError{Type: "unsupported_profile", Message: "External Agent execution is unavailable in this workflow."}
			}
			owner := rt.Owner
			if rt.Standalone {
				owner.Run = ""
			}
			if owner.Run != "" && owner.Run != in.RunID {
				return out, nativeError(domain.ErrAgentBinding)
			}
			return rt.External(ctx, owner, rt.InvokeFrom, in)
		}
		if rt.Sessions == nil || rt.Backend == nil {
			return out, nativeError(domain.ErrAgentUnavailable)
		}
		owner := rt.Owner
		if rt.Standalone {
			owner.Run = ""
		}
		scope, err := NativeScope(owner, in)
		if err != nil {
			return out, nativeError(err)
		}
		if scope.Owner.Run != "" && scope.Owner.Run != in.RunID {
			return out, nativeError(domain.ErrAgentBinding)
		}
		session, err := rt.Sessions.Open(ctx, scope)
		if err != nil {
			return out, nativeError(err)
		}
		if session.Scope != scope {
			return out, nativeError(domain.ErrAgentBinding)
		}
		out.Process = session.Process()
		soul, err := domain.ParseAgentSoul(session.Config)
		if err != nil {
			return out, &engine.NodeError{Type: "agent_model_not_configured", Message: "Workflow Agent node requires Agent Soul model config."}
		}
		if err = rt.LoadSkills(ctx, session, &soul); err != nil {
			return out, nativeError(err)
		}
		var job NativeJob
		d := json.NewDecoder(strings.NewReader(session.Job))
		d.UseNumber()
		// A failure branch also makes this a branch node, independently of Agent output routes.
		config := in.Node.Data()
		routes, _ := config["agent_output_routes"].(engine.Fields)
		if !json.Valid([]byte(session.Job)) || d.Decode(&job) != nil || job.Routes.Enabled != (routes["enabled"] == true) {
			return out, nativeError(domain.ErrAgentRequest)
		}
		input, err := job.Context(in.Variables)
		if err != nil {
			return out, nativeError(err)
		}
		output, err := job.OutputLayer(in.Variables)
		if err != nil {
			return out, nativeError(err)
		}
		request := NativeRequest{Calls: rt.Calls, Session: session, Soul: soul, Mode: job.Mode, InvokeFrom: rt.InvokeFrom, Trace: rt.Trace, Context: input, Output: output}
		activity := nativeActivity{in: in}
		if output == nil && config["error_strategy"] != "default-value" {
			activity.emit = emit
		}
		history := engine.Fields{}
		for {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			if rt.Resources != nil {
				request.Resources, err = rt.Resources(ctx, in, request.Session, soul)
				if err != nil {
					return out, nativeError(err)
				}
			}
			if rt.Tracing != nil {
				request.Tracing = rt.Tracing.PrepareAgent(ctx, scope, session.Agent, rt.TraceSession, request.Attempt)
			}
			req, err := request.Build(ctx, rt.Models)
			if err != nil {
				return out, nativeError(err)
			}
			if request.Attempt == 0 {
				out.Inputs["agent_backend_request"] = agentRequestLog(req)
			}
			log := maps.Clone(req.Metadata)
			maps.Copy(log, history)
			log["attempt"] = request.Attempt
			out.Metadata["agent_log"] = log
			activity.labels, activity.icons = request.Resources.Labels, request.Resources.Icons
			terminal, run, err := rt.execute(ctx, req, &request, &activity, log, &out)
			if err != nil {
				return out, nativeError(err)
			}
			check := nativeCheck{session: request.Session, run: run, resolve: rt.File}
			var publish func(engine.Fields) []string
			if rt.OutputFiles != nil {
				check.resolve, publish = rt.OutputFiles(req.Launch, outputCandidates(terminal.Data["output"]))
			}
			message, err := check.apply(ctx, job, terminal.Data["output"], request.Attempt, log, &out)
			if err != nil {
				return out, nativeError(err)
			}
			if message == "" {
				if publish != nil {
					if ids := publish(out.Outputs); len(ids) > 0 {
						log["published_tool_file_ids"] = ids
					}
				}
				return out, nil
			}
			for _, key := range []string{"action_logs", "action_logs_truncated", "input_text_truncations"} {
				if value, ok := log[key]; ok {
					history[key] = value
				}
			}
			request.Attempt++
			request.Context.User = input.User + message
		}
	}
}

func agentRequestLog(req domain.AgentRunRequest) engine.Fields {
	layers := []any{}
	for _, l := range req.Composition.Layers {
		switch l.Name {
		case "execution_context":
			cfg := maps.Clone(l.Config)
			delete(cfg, "tracing")
			layers = append(layers, engine.Fields{"name": l.Name, "config": domain.AgentLogValue(cfg)})
		case "agent_call", "agent_call_child":
			continue
		case "shell", "runtime", "config", "knowledge_fs", "tools", "core_tools", "knowledge", "user_prompt", "workflow_user_prompt", "workflow_node_job_prompt", "agent_soul_prompt":
			layers = append(layers, engine.Fields{"name": l.Name, "config": "[REDACTED]"})
		default:
			layers = append(layers, engine.Fields{"name": l.Name, "config": domain.AgentLogValue(l.Config)})
		}
	}
	return engine.Fields{"idempotency_key": req.Key, "metadata": req.Metadata, "composition": engine.Fields{"schema_version": 2, "layers": layers}}
}
