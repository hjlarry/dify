package transport

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"net/http"
)

func (a API) estimates(mux *http.ServeMux) {
	for _, path := range []string{console + "/indexing-estimate", console + "/notion-indexing-estimate"} {
		a.handle(mux, "POST", path, "", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			var e domain.Estimate
			if !httpserver.DecodeJSON(w, r, &e, maxBody) {
				return nil
			}
			notion := path == console+"/notion-indexing-estimate"
			if !notion {
				scene := "dataset_create_and_management"
				if e.Dataset != "" {
					id, err := uuid.Parse(e.Dataset)
					if err != nil {
						return domain.ErrMissing
					}
					e.Dataset = id.String()
					scene = "dataset_use"
				}
				var err error
				s, err = a.Service.Console(r.Context(), e.Dataset, scene, false)
				if err != nil {
					return err
				}
			}
			out, err := a.Service.NewEstimate(r.Context(), s, e, notion)
			return respond(w, 200, out, err)
		})
	}
	for _, suffix := range []string{doc + "/indexing-estimate", "/{dataset}/batch/{batch}/indexing-estimate"} {
		a.handle(mux, "GET", console+suffix, "dataset_use", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			out, err := a.Service.ExistingEstimate(r.Context(), s, r.PathValue("document"), r.PathValue("batch"))
			return respond(w, 200, out, err)
		})
	}
}
