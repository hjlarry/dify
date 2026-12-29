package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (a API) trigger(all, single bool) consoleAction {
	return func(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
		if !workflowMode(w, mode, false) {
			return
		}
		ids := []string{r.PathValue("node")}
		if !single {
			var body struct {
				ID  string   `json:"node_id"`
				IDs []string `json:"node_ids"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				reject(w, err)
				return
			}
			ids = []string{body.ID}
			if all {
				ids = body.IDs
			}
			if ids == nil || !all && ids[0] == "" {
				httpserver.WriteError(w, 400, "invalid_param", "Trigger node is required")
				return
			}
		}
		target := domain.Target{Principal: p, Draft: true}
		draft, err := a.Service.Runs.Definition(r.Context(), target)
		if err != nil {
			rejectDraft(w, err)
			return
		}
		id, inputs, err := a.Triggers.PollTrigger(r.Context(), p, draft.Graph, ids, single)
		if err != nil {
			rejectDraft(w, err)
			return
		}
		if id == "" {
			httpserver.WriteJSON(w, 200, engine.Fields{"status": "waiting", "retry_in": 2000})
			return
		}
		req := workflow.Request{Target: target, ExpectedGraph: draft.Graph, Origin: "debugger", Entry: id, Inputs: inputs}
		if single {
			result, err := a.Service.SingleNode(r.Context(), req, id)
			if err != nil {
				rejectDraft(w, err)
				return
			}
			httpserver.WriteJSON(w, 200, result)
			return
		}
		e, err := a.Service.Submit(r.Context(), req)
		if err != nil {
			rejectDraft(w, err)
			return
		}
		a.respond(w, r, e, true)
	}
}
