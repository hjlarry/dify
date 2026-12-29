package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) templates(mux *http.ServeMux) {
	const root = "/explore/apps"
	for _, path := range []string{root, root + "/learn-dify", root + "/{template}"} {
		a.handle(mux, "GET", path, "", false, func(w http.ResponseWriter, r *http.Request, _ domain.Scope) error {
			if a.Service.Templates == nil {
				return domain.ErrTemplateMissing
			}
			var result domain.View
			var err error
			if id := r.PathValue("template"); id != "" {
				result, err = a.Service.Templates.Detail(r.Context(), id)
			} else {
				result, err = a.Service.Templates.Page(r.Context(), r.URL.Query().Get("language"), path == root+"/learn-dify")
			}
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, 200, result)
			return nil
		})
	}
}
