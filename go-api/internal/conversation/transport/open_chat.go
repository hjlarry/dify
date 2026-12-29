package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
)

func openReplyHint(op, app, conversation string) fields {
	return fields{"op": op, "summary": "Reply in this conversation", "input": fields{
		"app_id": app, "conversation_id": conversation, "query": nil, "inputs": fields{},
	}}
}

func withOpenReplyHint(raw json.RawMessage, op, app string) any {
	var event map[string]json.RawMessage
	var conversation string
	if json.Unmarshal(raw, &event) != nil || json.Unmarshal(event["conversation_id"], &conversation) != nil || conversation == "" {
		return raw
	}
	hints, err := json.Marshal([]fields{openReplyHint(op, app, conversation)})
	if err != nil {
		return raw
	}
	event["hints"] = hints
	return event
}

func (a API) openChat(mode string, draft bool) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	op := "run.console_app.chat"
	if mode == "advanced-chat" {
		op = "run.console_app.advanced_chat"
	}
	if draft {
		op = "test.console_app.advanced_chat"
	}
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		req, job, ok := a.openStart(w, r, c, mode, draft, op)
		if !ok {
			return
		}
		a.streamOpenChat(w, r, req, op, job)
	}
}

func (a API) streamOpenChat(w http.ResponseWriter, r *http.Request, req domain.Request, op string, job *jobStart) {
	ctx := r.Context()
	var writer *sse.Writer
	emit := func(kind string, raw json.RawMessage) error {
		if writer == nil {
			var err error
			writer, err = sse.NewWriter(w)
			if err != nil {
				return err
			}
			if req.Mode != "advanced-chat" {
				auditOpenRun(ctx, req.Caller)
			}
		}
		switch kind {
		case "ping":
			return writer.WritePing()
		case "message_end":
			return writer.WriteData(withOpenReplyHint(raw, op, req.App))
		case "human_input_required":
			if req.Origin != "debugger" {
				return writer.WriteData(withOpenFormHints(raw, req.App))
			}
		}
		return writer.WriteData(raw)
	}
	var err error
	if req.Mode == "advanced-chat" {
		turn, admission := a.Service.Chatflow(ctx, req)
		if admission != nil {
			job.discard(r)
			a.rejectOpenRun(w, r, req, admission)
			return
		}
		auditOpenRun(ctx, req.Caller)
		if req.AutoName && turn.Fresh && turn.Origin != "debugger" {
			a.Service.AutoName(turn)
		}
		if a.launchOpen(w, r, job, req.App, turn.Run, turn.Task, turn.Message, turn.Conversation) {
			return
		}
		_, err = a.Service.FollowChatflow(ctx, turn, emit)
	} else {
		_, err = a.Service.Generate(ctx, req, emit)
	}
	if err == nil || ctx.Err() != nil {
		return
	}
	if writer == nil {
		a.rejectOpenRun(w, r, req, err)
		return
	}
	_ = writer.WriteData(fields{"event": "error", "status": 500, "code": "internal_server_error", "message": "Chat stream interrupted."})
}

func (a API) openStopTask(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	if c.App.Mode != "chat" && c.App.Mode != "agent-chat" {
		httpserver.OpenModeMismatch(w)
		return
	}
	err := a.Service.StopTask(r.Context(), openActor(c), r.PathValue("task_id"))
	switch {
	case errors.Is(err, domain.ErrTask), errors.Is(err, domain.ErrInvalid):
		httpserver.WriteError(w, 404, "not_found", domain.ErrTask.Error())
	case err != nil:
		reject(w, err)
	default:
		httpserver.WriteJSON(w, 200, fields{"result": "success"})
	}
}
