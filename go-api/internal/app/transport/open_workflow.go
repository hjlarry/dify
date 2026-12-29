package transport

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) workflowOp(kind string, fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		if c.App.Mode != "workflow" && c.App.Mode != "advanced-chat" {
			httpserver.OpenModeMismatch(w)
			return
		}
		scope, err := a.Service.OpenSettingScope(r.Context(), c, kind, r.Method != http.MethodGet)
		if err == nil {
			err = fn(w, r, scope)
		}
		var rejected *identity.Rejection
		switch {
		case err == nil:
			return
		case errors.Is(err, domain.ErrNoDraft):
			httpserver.WriteError(w, 404, "draft_not_found", "This app has no draft.")
		case errors.Is(err, domain.ErrMaskedSecret):
			httpserver.WriteError(w, 400, "secret_mask_unknown_id", "The value is the masked secret placeholder, but env_id is not an existing secret.")
		case errors.As(err, &rejected) && rejected.Code == "invalid_param":
			httpserver.WriteError(w, 400, "bad_request", rejected.Message)
		default:
			fail(w, err)
		}
	}
}

func (a API) openEnvironment(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	id := r.PathValue("env_id")
	patch := domain.PatchVariables{Strict: true}
	switch r.Method {
	case http.MethodGet:
		vars, err := a.Service.Apps.DraftEnvironment(r.Context(), scope)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, domain.View{"data": vars})
		return nil
	case http.MethodDelete:
		patch.Deleted = []string{id}
	case http.MethodPut:
		b, ok := httpserver.ReadOpenBody(w, r, "EnvVariableSetPayload", bodyLimit)
		if !ok {
			return nil
		}
		name := b.String("name", true, 0)
		typ, present := b.Take("value_type", true)
		if present && typ != "string" && typ != "number" && typ != "secret" {
			b.Reject("value_type", "enum", "Input should be 'string', 'number' or 'secret'")
		}
		value, _ := b.Take("value", true)
		description := b.StringDefault("description", "", 0)
		if !b.Valid(w) {
			return nil
		}
		if flag, ok := value.(bool); ok && typ == "number" {
			// The reference factory accepts a boolean as a Python integer.
			value = json.Number("0")
			if flag {
				value = json.Number("1")
			}
		}
		patch.Upserts = []domain.Variable{{ID: id, Name: *name, Type: typ.(string), Value: value, Description: description}}
	}
	if err := a.Service.Apps.EditDraft(r.Context(), scope, domain.DraftEdit{Environment: &patch}); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}

func (a API) openVersions(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	b := httpserver.OpenQuery(r)
	f := domain.Selection{Page: b.QueryInt("page", 1, 1, math.MaxInt), Limit: b.QueryInt("limit", 20, 1, 100), NamedOnly: b.BoolDefault("named_only", false)}
	if !b.ValidFields(w) {
		return nil
	}
	items, err := a.Service.Apps.PublishedVersions(r.Context(), scope, f)
	if err != nil {
		return err
	}
	more := len(items) > f.Limit
	hints := []domain.View{}
	if more {
		items = items[:f.Limit]
		next := domain.View{"app_id": scope.App, "page": f.Page + 1, "limit": f.Limit, "named_only": f.NamedOnly}
		hints = append(hints, domain.View{"summary": "Next page", "op": "get.console_app.version", "input": next, "form": nil})
	}
	httpserver.WriteJSON(w, 200, domain.View{"data": items, "hints": hints, "page": f.Page, "limit": f.Limit, "has_more": more})
	return nil
}
