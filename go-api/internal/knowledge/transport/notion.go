package transport

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"
)

func (a API) notion(root *http.ServeMux) {
	a.notionBindings(root)
	a.handle(root, "GET", "/console/api/notion/pre-import/pages", "", false, a.notionPages)
	a.handle(root, "GET", "/console/api/notion/pages/{page}/{kind}/preview", "", false, a.notionPreview)
}
func (a API) notionPages(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if id := r.URL.Query().Get("dataset_id"); id != "" {
		uid, err := uuid.Parse(id)
		if err != nil {
			return domain.ErrMissing
		}
		s, err = a.Service.Console(r.Context(), uid.String(), "dataset_readonly", false)
		if err != nil {
			return err
		}
	}
	result, err := a.Service.NotionPages(r.Context(), s, r.URL.Query().Get("credential_id"))
	return respond(w, 200, result, err)
}
func (a API) notionPreview(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	id, err := uuid.Parse(r.PathValue("page"))
	if err != nil {
		return domain.ErrDocument
	}
	content, err := a.Service.PreviewNotion(r.Context(), s, r.URL.Query().Get("credential_id"), id.String(), r.PathValue("kind"))
	return respond(w, 200, object{"content": content}, err)
}
