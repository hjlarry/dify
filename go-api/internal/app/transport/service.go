package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type ServiceAuth interface {
	Handler(bool, func(*http.Request) (string, error), http.HandlerFunc) http.HandlerFunc
}

func (a API) RegisterService(mux *http.ServeMux, tokens ServiceAuth) {
	read := func(path string, load func(*http.Request, identity.ServiceSubject) (domain.View, error)) {
		mux.HandleFunc("GET /v1/"+path, tokens.Handler(false, nil, func(w http.ResponseWriter, r *http.Request) {
			sub, ok := identity.Service(r.Context())
			if !ok {
				fail(w, identity.ErrInvalidKey)
				return
			}
			switch sub.Mode {
			case "workflow", "advanced-chat", "chat", "agent-chat", "agent":
			default:
				fail(w, identity.ErrAppMissing)
				return
			}
			data, err := load(r, sub)
			if err != nil {
				fail(w, err)
				return
			}
			httpserver.WriteJSON(w, 200, data)
		}))
	}
	read("parameters", func(r *http.Request, sub identity.ServiceSubject) (domain.View, error) {
		return a.Service.ServiceParameters(r.Context(), sub, a.Files.Limits)
	})
	read("meta", func(r *http.Request, sub identity.ServiceSubject) (domain.View, error) {
		return a.Service.ServiceMeta(r.Context(), sub)
	})
	read("info", func(r *http.Request, sub identity.ServiceSubject) (domain.View, error) {
		return a.Service.Apps.PublicAppInfo(r.Context(), sub.TenantID, sub.AppID)
	})
	read("site", func(r *http.Request, sub identity.ServiceSubject) (domain.View, error) {
		return a.Service.PublicSite(r.Context(), sub, a.Files)
	})
}
