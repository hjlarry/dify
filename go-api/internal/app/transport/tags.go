package transport

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) tags(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST"} {
		a.handle(mux, method, "/tags", "", false, a.tag)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		a.handle(mux, method, "/tags/{tag}", "", false, a.tag)
	}
	for _, path := range []string{"/tag-bindings", "/tag-bindings/remove"} {
		a.handle(mux, "POST", path, "", false, a.bind)
	}
}

func (a API) tag(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	ctx := r.Context()
	if r.Method == "GET" {
		q := r.URL.Query()
		if domain.TargetName(q.Get("type")) == "" {
			return domain.ErrInvalid
		}
		tags, err := a.Service.Apps.TagsFor(ctx, s, q.Get("type"), q.Get("keyword"))
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, tags)
		return nil
	}
	var tag domain.Tag
	if r.Method != "DELETE" {
		if !httpserver.DecodeJSON(w, r, &tag, bodyLimit) {
			return nil
		}
		if tag.Name == "" || utf8.RuneCountInString(tag.Name) > 50 {
			return domain.ErrInvalid
		}
	}
	tag.ID = r.PathValue("tag")
	if tag.ID != "" {
		if uuid.Validate(tag.ID) != nil {
			return domain.ErrTagMissing
		}
		kind, err := a.Service.Apps.TagPool(ctx, s, tag.ID)
		if err != nil {
			return err
		}
		tag.Type = kind
	}
	if err := a.Service.EditTags(ctx, tag.Type, "", r.Method == "DELETE"); err != nil {
		return err
	}
	if r.Method == "DELETE" {
		if err := a.Service.Apps.DeleteTag(ctx, s, tag.ID, tag.Type); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}
	result, err := a.Service.Apps.SaveTag(ctx, s, tag)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) bind(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var b domain.Binding
	if !httpserver.DecodeJSON(w, r, &b, bodyLimit) {
		return nil
	}
	remove := strings.HasSuffix(r.URL.Path, "/remove")
	if b.IDs == nil || uuid.Validate(b.Target) != nil {
		return domain.ErrInvalid
	}
	selected, err := ids(b.IDs)
	if err != nil || remove && len(selected) == 0 {
		return domain.ErrInvalid
	}
	b.IDs = selected
	if err := a.Service.EditTags(r.Context(), b.Kind, b.Target, false); err != nil {
		return err
	}
	if err := a.Service.Apps.BindTags(r.Context(), s, b, remove); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}
