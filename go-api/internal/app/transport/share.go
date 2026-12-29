package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type WebAuth interface {
	WebRequired(http.HandlerFunc) http.HandlerFunc
	WebError(http.ResponseWriter, *http.Request, error)
}

type Share struct {
	Service *usecase.Service
	Auth    WebAuth
	Files   uploads.Files
}

func (a Share) Register(mux *http.ServeMux) {
	a.read(mux, "/api/site", func(r *http.Request, sub identity.WebSubject) (domain.View, error) {
		return a.Service.SharedSite(r.Context(), sub, a.Files)
	})
	a.read(mux, "/api/parameters", func(r *http.Request, sub identity.WebSubject) (domain.View, error) {
		return a.Service.SharedParameters(r.Context(), sub, a.Files.Limits)
	})
	a.read(mux, "/api/meta", func(r *http.Request, sub identity.WebSubject) (domain.View, error) {
		return a.Service.SharedMeta(r.Context(), sub)
	})
}

func (a Share) read(mux *http.ServeMux, path string, load func(*http.Request, identity.WebSubject) (domain.View, error)) {
	mux.HandleFunc("GET "+path, a.Auth.WebRequired(func(w http.ResponseWriter, r *http.Request) {
		user, _ := identity.Web(r.Context())
		item, err := load(r, user)
		if err != nil {
			a.Auth.WebError(w, r, err)
			return
		}
		httpserver.WriteJSON(w, 200, item)
	}))
}
