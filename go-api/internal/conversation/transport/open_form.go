package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func openFormError(w http.ResponseWriter, id string, err error) {
	switch {
	case errors.Is(err, run.ErrNoForm):
		httpserver.WriteError(w, 404, "form_not_found", "No human-input form matches this token. It may be wrong, expired, or already submitted.")
	case errors.Is(err, run.ErrFormSurface):
		httpserver.WriteJSON(w, 403, fields{"status": 403, "code": "recipient_surface_mismatch", "message": "This form's recipient can't be submitted via the OpenAPI surface.", "hint": "Action it through its channel (web app or console)."})
	default:
		reject(w, execution.FormFailure(id, err))
	}
}

func (a API) openForm(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	flows := a.Service.Workflows
	forms := flows.FormService()
	if forms == nil {
		openFormError(w, "", run.ErrNoForm)
		return
	}
	token := r.PathValue("form_token")
	actor := openActor(c)
	f, _, err := forms.Active(r.Context(), actor.Principal, actor.Origin, token)
	if errors.Is(err, run.ErrFormSurface) || r.Method == "GET" && err != nil {
		openFormError(w, f.ID, err)
		return
	}
	if r.Method == "GET" {
		httpserver.WriteJSON(w, 200, execution.FormDefinition(f))
		return
	}
	u := openUploads{caller: c, service: flows.Knowledge}
	defer u.close()
	b, ok := httpserver.ReadOpenBody(w, r, "OpenApiFormSubmitPayload", u.bodyLimit(), "files")
	if !ok {
		return
	}
	raw, ok := u.read(w, r, b, "files", false, true)
	if !ok {
		return
	}
	req := domain.Request{Caller: actor}
	if supplied, exists := b.Take("inputs", true); exists {
		if data, valid := supplied.(fields); valid {
			req.Inputs = data
		} else {
			b.Reject("inputs", "dict_type", "Input should be a valid dictionary")
		}
	}
	action := b.String("action", true, 0)
	vars := openFileVariables(b, raw)
	if !b.ValidFields(w) {
		return
	}
	if err != nil {
		openFormError(w, f.ID, err)
		return
	}
	if err = u.materialize(r.Context(), &req, vars, nil); err != nil {
		reject(w, err)
		return
	}
	f, err = flows.AcceptForm(r.Context(), actor.Principal, actor.Origin, token, *action, req.Inputs)
	if err != nil {
		openFormError(w, f.ID, err)
		return
	}
	a.Launcher.Start(f.Run)
	httpserver.WriteJSON(w, 200, fields{"hints": []fields{{"summary": "Follow the resumed run", "op": "get.run.event",
		"input": fields{"app_id": actor.App, "run_id": f.Run, "include_state_snapshot": true, "continue_on_pause": false}}}})
}
