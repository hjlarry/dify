package transport

import (
	"errors"
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func formError(w http.ResponseWriter, id string, err error) {
	switch {
	case errors.Is(err, domain.ErrFormSubmitted):
		httpserver.WriteError(w, 412, "human_input_form_submitted", "This form has already been submitted by another user, form_id="+id)
	case errors.Is(err, domain.ErrFormExpired):
		httpserver.WriteError(w, 412, "human_input_form_expired", "This form has expired, form_id="+id)
	case errors.Is(err, domain.ErrNoForm):
		httpserver.WriteError(w, 404, "not_found", "Form not found")
	case errors.Is(err, domain.ErrFormData):
		httpserver.WriteError(w, 400, "invalid_form_data", strings.TrimPrefix(err.Error(), domain.ErrFormData.Error()+": "))
	default:
		reject(w, err)
	}
}

func formDefinition(f domain.FormRecord) engine.Fields {
	d := f.Definition
	defaults := map[string]string{}
	for k, raw := range d.Defaults {
		v, err := engine.NewValue(raw)
		if err != nil || raw == nil {
			defaults[k] = ""
			continue
		}
		switch raw.(type) {
		case []any, engine.Fields:
			defaults[k] = v.Text()
		default:
			defaults[k] = v.Diagnostic()
		}
	}
	return engine.Fields{"form_content": d.Rendered, "inputs": d.Inputs, "resolved_default_values": defaults, "user_actions": d.Actions, "expiration_time": f.Expires.Unix()}
}

func (a API) getForm(w http.ResponseWriter, r *http.Request) {
	_, p := serviceSubject(r)
	forms := a.Service.FormService()
	if forms == nil {
		formError(w, "", domain.ErrNoForm)
		return
	}
	f, _, err := forms.Active(r.Context(), p, "service-api", r.PathValue("token"))
	if err != nil {
		formError(w, f.ID, err)
		return
	}
	httpserver.WriteJSON(w, 200, formDefinition(f))
}

func (a API) postForm(w http.ResponseWriter, r *http.Request, b payload) {
	_, p := serviceSubject(r)
	a.accept(w, r, b, p, "service-api")
}

func (a API) accept(w http.ResponseWriter, r *http.Request, b payload, p domain.Principal, origin string) {
	if b.Inputs == nil {
		httpserver.MissingFields(w, "inputs")
		return
	}
	if b.Action == "" {
		httpserver.MissingFields(w, "action")
		return
	}
	f, err := a.Service.AcceptForm(r.Context(), p, origin, r.PathValue("token"), b.Action, b.Inputs)
	if err != nil {
		formError(w, f.ID, err)
		return
	}
	a.Launcher.Start(f.Run)
	httpserver.WriteJSON(w, 200, engine.Fields{})
}

func (a API) consoleForm(w http.ResponseWriter, r *http.Request) {
	sub, _ := identity.Console(r.Context())
	p := domain.Principal{Tenant: sub.ID, User: sub.AccountID, Role: "account"}
	if r.Method == "POST" {
		var body payload
		if err := decodeBody(w, r, &body); err != nil {
			reject(w, err)
			return
		}
		a.accept(w, r, body, p, "debugger")
		return
	}
	forms := a.Service.FormService()
	if forms == nil {
		formError(w, "", domain.ErrNoForm)
		return
	}
	f, _, err := forms.Active(r.Context(), p, "debugger", r.PathValue("token"))
	// The console may render a closed form, but a second submission always fails.
	if err != nil && !errors.Is(err, domain.ErrFormExpired) {
		formError(w, f.ID, err)
		return
	}
	d := f.Definition
	httpserver.WriteJSON(w, 200, engine.Fields{"form_content": d.Content, "rendered_content": d.Rendered, "expiration_time": f.Expires.Unix(), "node_title": d.Title, "display_in_ui": d.Display,
		"inputs": d.Inputs, "user_actions": d.Actions, "default_values": d.Defaults})
}
