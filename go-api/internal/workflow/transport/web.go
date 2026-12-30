package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (a API) RegisterWeb(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/form/human_input/{token}/upload-token", a.webFormLimit("upload_token", a.webFormGrant))
	mux.HandleFunc("GET /api/form/human_input/{token}", a.webFormLimit("access", a.webForm))
	mux.HandleFunc("POST /api/form/human_input/{token}", a.webFormLimit("submit", a.webForm))
	mux.HandleFunc("POST /api/workflows/run", a.WebRequired(a.webRun))
	mux.HandleFunc("POST /api/workflows/tasks/{task_id}/stop", a.WebRequired(a.webStop))
	mux.HandleFunc("GET /api/workflow/{run_id}/events", a.WebRequired(a.webEvents))
}

func webSubject(r *http.Request) (identity.WebSubject, domain.Principal) {
	sub, _ := identity.Web(r.Context())
	return sub, domain.Principal{Tenant: sub.Tenant, App: sub.App, User: sub.User, Role: "end-user"}
}

// The WebApp always streams its current publication. Fields used by other
// clients to select an actor, revision or response mode cannot override it.
func (a API) webRun(w http.ResponseWriter, r *http.Request) {
	sub, p := webSubject(r)
	if !workflowMode(w, sub.Mode, false) {
		return
	}
	var b struct {
		connection.RunInput
		Inputs engine.Fields   `json:"inputs"`
		Files  []engine.Fields `json:"files"`
	}
	if err := decodeBody(w, r, &b); err != nil {
		reject(w, err)
		return
	}
	if b.Inputs == nil {
		httpserver.MissingFields(w, "inputs")
		return
	}
	trace, session, err := traces(r, payload{})
	if err != nil {
		reject(w, err)
		return
	}
	e, err := a.Service.Submit(r.Context(), workflow.Request{Target: domain.Target{Principal: p}, Origin: "web-app", Session: sub.Session,
		Connections: b.RunInput, Inputs: b.Inputs, Files: b.Files, Trace: trace, TraceSession: session})
	if err != nil {
		reject(w, err)
		return
	}
	a.respond(w, r, e, true)
}

func (a API) webEvents(w http.ResponseWriter, r *http.Request) {
	sub, p := webSubject(r)
	if workflowMode(w, sub.Mode, true) {
		a.subscribe(w, r, p, "web-app")
	}
}

func (a API) webStop(w http.ResponseWriter, r *http.Request) {
	sub, p := webSubject(r)
	if workflowMode(w, sub.Mode, false) {
		a.stopRun(w, r, p)
	}
}
