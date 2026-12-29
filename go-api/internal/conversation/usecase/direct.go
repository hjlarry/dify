package usecase

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// Keep credentials, raw plugin errors and internal settlement details off the wire.
func DirectFailure(err error) *identity.Rejection {
	var plugin *provider.PluginError
	var limit domain.IterationError
	switch {
	case errors.Is(err, run.ErrAgentUnavailable):
		return identity.Reject(503, "agent_backend_unavailable", "Agent backend unavailable.")
	case errors.Is(err, run.ErrAgentInterrupted), errors.Is(err, run.ErrAgentRequest), errors.Is(err, run.ErrAgentStream):
		return identity.Reject(400, "completion_request_error", "Agent request failed.")
	case errors.Is(err, domain.ErrAgentNotPublished):
		return identity.Reject(400, "agent_not_published", domain.ErrAgentNotPublished.Error())
	case errors.Is(err, run.ErrAgentBinding), errors.Is(err, run.ErrAgentConflict):
		return identity.Reject(400, "app_unavailable", "Conversation participant Binding is unavailable")
	case errors.As(err, &limit):
		return identity.Reject(400, "completion_request_error", limit.Error())
	case errors.Is(err, moderation.ErrUnavailable):
		return identity.Reject(503, "moderation_unavailable", moderation.ErrUnavailable.Error())
	case errors.Is(err, commercial.ErrQuotaExceeded):
		return identity.Reject(400, "provider_quota_exceeded", "Your quota for Dify Hosted OpenAI has been exhausted. Please go to Settings -> Model Provider to complete your own provider credentials.")
	case errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrCredentialMissing):
		return identity.Reject(400, "provider_not_initialize", "No valid model provider credentials found. Please go to Settings -> Model Provider to complete your provider credentials.")
	case errors.Is(err, provider.ErrMissing), errors.Is(err, domain.ErrConfig):
		return identity.Reject(400, "app_unavailable", domain.ErrConfig.Error())
	case errors.As(err, &plugin):
		if plugin.Kind == "InvokeRateLimitError" || plugin.Status == 429 {
			return identity.Reject(429, "rate_limit_error", "Rate limit exceeded. Please try again later.")
		}
		return identity.Reject(400, "completion_request_error", "Completion request failed.")
	case errors.Is(err, provider.ErrProtocol), errors.Is(err, provider.ErrDaemon):
		return identity.Reject(400, "completion_request_error", "Completion request failed.")
	default:
		return execution.Failure(err)
	}
}

func Send(emit Emit, frame Object) error {
	if emit == nil {
		return nil
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	kind, _ := frame["event"].(string)
	return emit(kind, b)
}

func Frame(t domain.Turn, kind string, extra Object) Object {
	frame := Object{"event": kind, "task_id": t.Task, "id": t.Message, "message_id": t.Message, "created_at": t.Created.Unix()}
	frame["conversation_id"] = t.Conversation
	maps.Copy(frame, extra)
	return frame
}

func Delta(t domain.Turn, emit Emit, text string) error {
	if emit == nil || text == "" {
		return nil
	}
	kind := "message"
	fields := Object{"answer": text}
	if t.Mode == "agent-chat" || t.Mode == "agent" {
		kind = "agent_message"
	} else {
		fields["from_variable_selector"] = []string{}
	}
	return Send(emit, Frame(t, kind, fields))
}

func DirectEnd(t domain.Turn, reply run.Reply, files []Object, err error, emit Emit) (Object, error) {
	if err != nil {
		failure := DirectFailure(err)
		if emit == nil {
			return nil, failure
		}
		frame := Frame(t, "error", Object{"status": failure.Status, "code": failure.Code, "message": failure.Message})
		delete(frame, "id")
		if t.Mode != "agent" || t.Origin != "debugger" {
			delete(frame, "task_id")
		}
		return nil, Send(emit, frame)
	}
	frame, err := ReplyFrame(t, reply, run.StreamEvent{}, emit != nil)
	if err != nil {
		return nil, err
	}
	if emit != nil && len(files) > 0 {
		frame["files"] = files
	}
	return frame, Send(emit, frame)
}
