package transport

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) external(mux *http.ServeMux) {
	const base = console + "/external-knowledge-api"
	for _, path := range []string{base, base + "/{template}", base + "/{template}/use-check"} {
		a.handle(mux, "GET", path, "", false, a.template)
	}
	const connect = "dataset_external_connect"
	a.handle(mux, "POST", base, connect, false, a.template)
	a.handle(mux, "PATCH", base+"/{template}", connect, false, a.template)
	a.handle(mux, "DELETE", base+"/{template}", connect, false, a.template)
	a.handle(mux, "POST", console+"/external", connect, false, a.createExternal)
	a.handle(mux, "POST", console+"/{dataset}/external-hit-testing", "dataset_pipeline_test", false, a.externalHit)
}

func (a API) template(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	id := r.PathValue("template")
	if id != "" && uuid.Validate(id) != nil {
		return domain.ErrTemplate
	}
	ctx := r.Context()
	switch r.Method {
	case "GET", "HEAD":
		if id == "" {
			f, err := pageFilter(r, 20, 100)
			if err != nil {
				return err
			}
			page, err := a.Service.Store.Templates(ctx, scope.Tenant, id, f)
			return respond(w, 200, page, err)
		}
		row, err := a.Service.Template(ctx, scope, id)
		if err != nil {
			return err
		}
		if strings.HasSuffix(r.URL.Path, "/use-check") {
			n := len(row["dataset_bindings"].([]object))
			row = object{"count": n, "is_using": n > 0}
		}
		return respond(w, 200, row, nil)
	case "DELETE":
		return respond(w, 204, nil, a.Service.Store.DeleteTemplate(ctx, scope.Tenant, id))
	default:
		var input struct {
			Name     string                  `json:"name"`
			Settings domain.ExternalSettings `json:"settings"`
		}
		if !httpserver.DecodeJSON(w, r, &input, maxBody) {
			return nil
		}
		row, err := a.Service.SaveTemplate(ctx, scope, id, input.Name, input.Settings)
		status := 200
		if id == "" {
			status = 201
		}
		return respond(w, status, row, err)
	}
}
func (a API) createExternal(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	var d domain.DatasetChange
	if !httpserver.DecodeJSON(w, r, &d, maxBody) {
		return nil
	}
	d.Provider, d.Permission, d.Technique = "external", "only_me", ""
	row, err := a.Service.Save(r.Context(), scope, d)
	return respond(w, 201, row, err)
}
func (a API) externalHit(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	var input struct {
		Query   string `json:"query"`
		Model   object `json:"external_retrieval_model"`
		Filters object `json:"metadata_filtering_conditions"`
	}
	if !httpserver.DecodeJSON(w, r, &input, maxBody) {
		return nil
	}
	row, err := a.Service.ExternalHit(r.Context(), scope, input.Query, input.Model, input.Filters)
	return respond(w, 200, row, err)
}
