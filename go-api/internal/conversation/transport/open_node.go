package transport

import (
	"errors"
	"net/http"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) openNode(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	flows := a.Service.Workflows
	u := openUploads{caller: c, service: flows.Knowledge}
	defer u.close()
	model := "NodeRunPayload"
	if c.App.Mode == "advanced-chat" {
		model = "AdvancedChatNodeRunPayload"
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, u.bodyLimit(), "files")
	if !ok {
		return
	}
	raw, ok := u.read(w, r, b, "files", false, true)
	if !ok {
		return
	}
	req := domain.Request{Caller: openActor(c), Inputs: openInputMap(b)}
	req.Origin = "debugger"
	files := openFileVariables(b, raw)
	if c.App.Mode == "advanced-chat" {
		if value, exists := b.Take("query", false); exists {
			if query, valid := value.(string); valid {
				req.Query = query
			} else {
				b.Reject("query", "string_type", "Input should be a valid string")
			}
		}
	}
	if !b.Valid(w) {
		return
	}
	target := run.Target{Principal: req.Principal, Draft: true}
	v, err := flows.Runs.Definition(r.Context(), target)
	if errors.Is(err, run.ErrNoWorkflow) {
		httpserver.WriteError(w, 404, "draft_not_found", "This app has no draft.")
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	graph, err := app.InspectGraph([]byte(v.Graph), true)
	if err != nil {
		reject(w, err)
		return
	}
	id := r.PathValue("node_id")
	kind, exists := graph.NodeType(id)
	if !exists {
		httpserver.WriteError(w, 404, "node_not_found", "The draft has no node with this id.")
		return
	}
	if kind == "loop" || kind == "iteration" {
		httpserver.WriteError(w, 400, "bad_request", "Loop and iteration nodes can't run alone; test them with a full draft run")
		return
	}
	if err = u.materialize(r.Context(), &req, files, nil); err != nil {
		reject(w, err)
		return
	}
	u.close()
	row, err := flows.SingleNode(r.Context(), workflow.Request{Origin: req.Origin, Target: target, ExpectedGraph: v.Graph, Inputs: req.Inputs, Query: req.Query, RejectUnreadInputs: true}, id)
	if err != nil {
		var bad *identity.Rejection
		if errors.As(err, &bad) && bad.Code == "invalid_param" {
			httpserver.WriteError(w, 400, "bad_request", bad.Message)
			return
		}
		a.rejectOpenRun(w, r, req, err)
		return
	}
	httpserver.WriteJSON(w, 200, row)
}
