package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (rt NativeRuntime) consume(ctx context.Context, request *NativeRequest, run domain.AgentRun, activity *nativeActivity, log engine.Fields, out *engine.Result) (domain.AgentEvent, error) {
	var terminal domain.AgentEvent
	detail := engine.Fields{"run_id": run.ID, "status": run.Status}
	log["agent_backend"] = detail
	var count, deltas, characters int
	var last string
	text := engine.Selector{activity.in.Node.ID, "text"}
	err := rt.Backend.Events(ctx, run.ID, "", func(e domain.AgentEvent) error {
		if e.Run != run.ID || terminal.Terminal() {
			return domain.ErrAgentStream
		}
		count++
		if e.Terminal() {
			terminal = e
			return nil
		}
		switch e.Type {
		case "run_started":
		case "pydantic_ai_event":
			detail["last_stream_event_id"] = e.ID
			if kind, ok := e.Data["event_kind"].(string); ok && kind != "" {
				detail["last_stream_event_kind"] = kind
			}
			if err := activity.handle(e); err != nil {
				return err
			}
			if e.Delta != "" {
				deltas++
				characters += utf8.RuneCountInString(e.Delta)
				if activity.emit != nil {
					if err := activity.emit(engine.Chunk{Selector: text, Text: e.Delta}); err != nil {
						return err
					}
				}
			}
		default:
			return domain.ErrAgentStream
		}
		if e.ID != "" {
			last = e.ID
		}
		return nil
	})
	detail["stream_event_count"] = count
	if deltas > 0 {
		detail["agent_message_delta_count"] = deltas
		detail["agent_message_delta_length"] = characters
	}
	if !terminal.Terminal() {
		if err == nil {
			err = domain.ErrAgentInterrupted
		}
		terminal = rt.stop(ctx, run.ID, last, err)
	}
	if terminal.Terminal() {
		if saveErr := rt.record(ctx, request, terminal, detail, out); err == nil {
			err = saveErr
		}
	}
	status := strings.TrimPrefix(terminal.Type, "run_")
	message := ""
	if err != nil {
		status = "failed"
		message = nativeError(err).Error()
	} else {
		switch terminal.Type {
		case "run_succeeded":
		case "run_cancelled":
			message, _ = toolDisplay(terminal.Data["message"])
			if message == "" {
				message = "Agent backend run was cancelled."
			}
			err = &engine.NodeError{Type: "agent_backend_run_cancelled", Message: message}
		case "run_failed":
			message, _ = toolDisplay(terminal.Data["error"])
			typ, _ := terminal.Data["error_type"].(string)
			if typ == "" {
				typ, _ = terminal.Data["reason"].(string)
			}
			if typ == "" {
				typ = "agent_backend_run_failed"
			}
			err = &engine.NodeError{Type: typ, Message: message}
		default:
			err = domain.ErrAgentStream
		}
	}
	if ctx.Err() != nil {
		activity.emit = nil
	}
	if closeErr := activity.finish(log, request.Attempt, status, message, request.ToolLimits); err == nil {
		err = closeErr
	}
	if deltas > 0 && activity.emit != nil && terminal.Terminal() {
		if flush := activity.emit(engine.Chunk{Selector: text, Final: true}); err == nil {
			err = flush
		}
	}
	if ctx.Err() != nil {
		return terminal, ctx.Err()
	}
	return terminal, err
}

// Even a disconnected caller must stop the running backend and give it a
// bounded opportunity to seal reservations and publish its cleanup snapshot.
func (rt NativeRuntime) stop(ctx context.Context, run, last string, cause error) domain.AgentEvent {
	reason := "event_stream_failed"
	if ctx.Err() != nil {
		reason = "workflow_graph_aborted"
	} else if errors.Is(cause, domain.ErrAgentInterrupted) {
		reason = "stream_ended_without_terminal_event"
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var terminal domain.AgentEvent
	if rt.Backend.Cancel(cleanup, run, reason) != nil || errors.Is(cause, domain.ErrAgentStream) {
		return terminal
	}
	_ = rt.Backend.Events(cleanup, run, last, func(e domain.AgentEvent) error {
		if e.Run != run {
			return domain.ErrAgentStream
		}
		if e.Type == "run_cancelled" {
			terminal = e
		}
		return nil
	})
	return terminal
}

func (rt NativeRuntime) record(ctx context.Context, request *NativeRequest, e domain.AgentEvent, detail engine.Fields, out *engine.Result) error {
	detail["status"], detail["terminal_event_id"] = strings.TrimPrefix(e.Type, "run_"), e.ID
	limits, err := request.ToolLimits.Merge(e.ToolLimits)
	if err != nil {
		return err
	}
	request.ToolLimits = limits
	if len(limits) > 0 {
		detail["tool_call_limits"] = limits
	}
	if state, ok := e.Data["session_snapshot"].(engine.Fields); ok {
		layers, _ := state["layers"].(engine.Fields)
		detail["session_snapshot"] = engine.Fields{"layer_count": len(layers)}
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		session, saveErr := rt.Sessions.Save(save, request.Session, state)
		cancel()
		detail["session_snapshot_persisted"] = saveErr == nil
		if saveErr != nil {
			detail["session_snapshot_persist_error"] = "workflow_agent_workspace_store_error"
			// Preserve the current run's in-memory continuation, without allowing
			// a later retry to overwrite another writer's persisted version.
			request.Session.Snapshot = state
		} else {
			request.Session = session
			request.saved = state
		}
	}
	if raw, ok := e.Data["usage"].(engine.Fields); ok {
		var usage engine.Usage
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &usage) != nil || usage.Prompt < 0 || usage.Completion < 0 || usage.Total < 0 || usage.Completion > math.MaxInt64-usage.Prompt {
			return domain.ErrAgentStream
		}
		if usage.Total == 0 {
			usage.Total = usage.Prompt + usage.Completion
		}
		if usage.Prompt > math.MaxInt64-out.Usage.Prompt || usage.Completion > math.MaxInt64-out.Usage.Completion || usage.Total > math.MaxInt64-out.Usage.Total {
			return domain.ErrAgentStream
		}
		out.Usage.Total += usage.Total
		out.Usage.Prompt += usage.Prompt
		out.Usage.Completion += usage.Completion
		out.Metadata["total_tokens"] = out.Usage.Total
		for _, k := range []string{"total_price", "currency"} {
			if raw[k] != nil {
				out.Metadata[k] = raw[k]
			}
		}
		detail["usage"] = domain.AgentLogValue(raw)
	}
	return nil
}
