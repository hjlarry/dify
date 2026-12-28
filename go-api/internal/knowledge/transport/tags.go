package transport

import (
	"github.com/google/uuid"
	"net/http"
	"strings"
	"unicode/utf8"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) tags(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
		a.handle(mux, method, service+"/tags", "", false, a.tag)
	}
	for _, path := range []string{"/tags/binding", "/tags/unbinding"} {
		a.handle(mux, "POST", service+path, "", false, a.bindTags)
	}
	a.handle(mux, "GET", service+"/{dataset}/tags", "", false, a.tag)
}

func (a API) tag(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	ctx := r.Context()
	account := app.Scope{Tenant: scope.Tenant, Account: scope.Account}
	tags := a.Service.Tags
	if r.Method == "GET" || r.Method == "HEAD" {
		if scope.Dataset != "" || scope.Resource {
			rows, err := a.Service.Store.GrantedTags(ctx, scope)
			if err != nil {
				return err
			}
			if scope.Dataset == "" {
				return respond(w, 200, rows, nil)
			}
			out := make([]object, 0, len(rows))
			for _, row := range rows {
				out = append(out, object{"id": row.ID, "name": row.Name})
			}
			return respond(w, 200, object{"data": out, "total": len(rows)}, nil)
		}
		if tags == nil {
			return identity.ErrUnavailable
		}
		rows, err := tags.TagsFor(ctx, account, "knowledge", "")
		return respond(w, 200, rows, err)
	}
	if scope.Resource {
		return domain.ErrResourceScope
	}
	if tags == nil {
		return identity.ErrUnavailable
	}
	var input struct {
		Name string `json:"name"`
		ID   string `json:"tag_id"`
	}
	if !httpserver.DecodeJSON(w, r, &input, maxBody) {
		return nil
	}
	if r.Method == "POST" {
		input.ID = ""
	} else if uuid.Validate(input.ID) != nil {
		return app.ErrTagMissing
	}
	if r.Method == "DELETE" {
		return respond(w, 204, nil, tags.DeleteTag(ctx, account, input.ID, "knowledge"))
	}
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 50 {
		return domain.Invalid("Invalid tag name.")
	}
	row, err := tags.SaveTag(ctx, account, app.Tag{ID: input.ID, Name: input.Name, Type: "knowledge"})
	return respond(w, 200, row, err)
}
func (a API) bindTags(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	var input struct {
		Target string   `json:"target_id"`
		IDs    []string `json:"tag_ids"`
		ID     string   `json:"tag_id"`
	}
	if !httpserver.DecodeJSON(w, r, &input, maxBody) {
		return nil
	}
	remove := strings.HasSuffix(r.URL.Path, "/unbinding")
	if remove && len(input.IDs) == 0 && input.ID != "" {
		input.IDs = []string{input.ID}
	}
	ids, err := domain.UniqueIDs(input.IDs)
	if err != nil || len(ids) == 0 {
		return domain.Invalid("Tag IDs is required.")
	}
	if uuid.Validate(input.Target) != nil {
		return domain.ErrMissing
	}
	scope.Dataset = input.Target
	if err = a.Service.Store.Access(r.Context(), scope); err != nil {
		return err
	}
	if a.Service.Tags == nil {
		return identity.ErrUnavailable
	}
	err = a.Service.Tags.BindTags(r.Context(), app.Scope{Tenant: scope.Tenant, Account: scope.Account}, app.Binding{Target: scope.Dataset, Kind: "knowledge", IDs: ids}, remove)
	return respond(w, 204, nil, err)
}
