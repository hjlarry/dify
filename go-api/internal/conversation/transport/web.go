package transport

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) RegisterWeb(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/chat-messages", a.webAction(a.webChat, true))
	mux.HandleFunc("POST /api/chat-messages/{task}/stop", a.webAction(a.stop, false))
	mux.HandleFunc("GET /api/messages", a.webQuery(a.messages))
	mux.HandleFunc("GET /api/messages/{answer}/suggested-questions", a.webQuery(a.suggested))
	mux.HandleFunc("POST /api/messages/{message}/feedbacks", a.webAction(a.feedback, true))
	mux.HandleFunc("GET /api/conversations", a.webQuery(a.conversations))
	mux.HandleFunc("DELETE /api/conversations/{conversation}", a.webAction(a.remove, false))
	mux.HandleFunc("POST /api/conversations/{conversation}/name", a.webAction(a.rename, true))
}

func webCaller(r *http.Request) domain.Caller {
	sub, _ := identity.Web(r.Context())
	return domain.Caller{Principal: run.Principal{Tenant: sub.Tenant, App: sub.App, User: sub.User, Role: "end-user"}, Mode: sub.Mode, Origin: "web-app", Session: sub.Session}
}

func (a API) webQuery(next func(http.ResponseWriter, *http.Request, domain.Caller)) http.HandlerFunc {
	return a.WebRequired(func(w http.ResponseWriter, r *http.Request) { next(w, r, webCaller(r)) })
}

func (a API) webAction(next action, body bool) http.HandlerFunc {
	return a.WebRequired(func(w http.ResponseWriter, r *http.Request) {
		for _, k := range []string{"conversation", "message"} {
			if id := r.PathValue(k); id != "" && uuid.Validate(id) != nil {
				httpserver.WriteError(w, 404, "not_found", "Not found.")
				return
			}
		}
		var b payload
		if body && !httpserver.DecodeJSON(w, r, &b, 16<<20) {
			return
		}
		next(w, r, webCaller(r), b)
	})
}

func (a API) webChat(w http.ResponseWriter, r *http.Request, c domain.Caller, b payload) {
	if c.Mode != "advanced-chat" && (b.ConnectionRevision != nil || b.Connections != nil && string(b.Connections) != "null") {
		httpserver.WriteError(w, 400, "bad_request", "Connection selections require a Chatflow app.")
		return
	}
	// The WebApp generates a title separately once the first answer arrives.
	// A request cannot select a draft or a different published workflow.
	auto := false
	b.AutoName, b.Workflow, b.Trace, b.TraceSession = &auto, "", nil, nil
	a.chat(w, r, c, b)
}
