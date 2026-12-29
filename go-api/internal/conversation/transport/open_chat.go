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
		uploads := openUploads{caller: c, service: a.Service.Workflows.Knowledge}
		req, ok := uploads.runRequest(w, r, mode, draft)
		if !ok {
			return
		}
		if mode == "chat" && r.Header.Get("X-Dify-Stream-Result") == "job" {
			httpserver.WriteJSON(w, 422, fields{"code": "job_not_supported", "status": 422, "message": "Chat, agent and completion apps cannot run as a job.", "hint": "Call it without the job header to stream it."})
			return
		}
		a.streamOpenChat(w, r, req, op)
	}
}

func (a API) streamOpenChat(w http.ResponseWriter, r *http.Request, req domain.Request, op string) {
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
			a.rejectOpenRun(w, r, req, admission)
			return
		}
		auditOpenRun(ctx, req.Caller)
		a.Launcher.Start(turn.Run)
		if req.AutoName && turn.Fresh && turn.Origin != "debugger" {
			a.Service.AutoName(turn)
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
