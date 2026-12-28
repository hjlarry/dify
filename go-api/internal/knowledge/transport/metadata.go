package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"net/http"
)

func (a API) metadata(mux *http.ServeMux) {
	const base = "/{dataset}/metadata"
	a.both(mux, "GET", base, "dataset_readonly", a.fields)
	a.both(mux, "POST", base, "dataset_edit", a.fields)
	a.both(mux, "PATCH", base+"/{field}", "dataset_edit", a.fields)
	a.both(mux, "DELETE", base+"/{field}", "dataset_edit", a.fields)
	a.handle(mux, "GET", console+"/metadata/built-in", "", false, a.builtin)
	a.handle(mux, "GET", service+base+"/built-in", "dataset_readonly", false, a.builtin)
	a.both(mux, "POST", base+"/built-in/{action}", "dataset_edit", a.builtin)
	a.both(mux, "POST", "/{dataset}/documents/metadata", "dataset_edit", a.setMetadata)
}
func (a API) fields(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if r.Method == "GET" || r.Method == "HEAD" {
		data, err := a.Service.Store.Metadata(r.Context(), scope)
		return respond(w, 200, data, err)
	}
	var f domain.Field
	if r.Method != "DELETE" && !httpserver.DecodeJSON(w, r, &f, maxBody) {
		return nil
	}
	f.ID = r.PathValue("field")
	out, err := a.Service.Store.ChangeField(r.Context(), scope, f, r.Method == "DELETE")
	switch r.Method {
	case "DELETE":
		return respond(w, 204, nil, err)
	case "POST":
		return respond(w, 201, out, err)
	}
	return respond(w, 200, out, err)
}
func metadataAction(w http.ResponseWriter, scope domain.Scope, err error) error {
	if scope.Service() {
		return success(w, err)
	}
	return respond(w, 204, nil, err)
}
func (a API) builtin(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if r.Method != "POST" {
		fields := domain.BuiltinMetadata()
		for _, f := range fields {
			delete(f, "id")
		}
		return respond(w, 200, object{"fields": fields}, nil)
	}
	act := r.PathValue("action")
	if act != "enable" && act != "disable" {
		return domain.Invalid("Unsupported metadata action: " + act)
	}
	return metadataAction(w, scope, a.Service.Store.Builtin(r.Context(), scope, act == "enable"))
}
func (a API) setMetadata(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	var input struct {
		Ops []domain.MetadataOperation `json:"operation_data"`
	}
	if !httpserver.DecodeJSON(w, r, &input, maxBody) {
		return nil
	}
	if input.Ops == nil {
		return domain.Invalid("operation_data is required.")
	}
	return metadataAction(w, scope, a.Service.Store.DocumentMetadata(r.Context(), scope, input.Ops))
}
