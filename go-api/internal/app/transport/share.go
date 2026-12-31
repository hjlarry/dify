package transport

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

// The Web client dereferences all required parameter objects on initial load.
// Disabled fields are wire defaults, independent of historical app settings.
//
//go:embed web-parameters-disabled.json
var disabledWebParameters []byte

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
		params, err := a.Service.SharedParameters(r.Context(), sub, a.Files.Limits)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(disabledWebParameters, &params); err != nil {
			return nil, err
		}
		return params, nil
	})
	a.registerConnections(mux)
	a.read(mux, "/api/connections/readme", func(r *http.Request, sub identity.WebSubject) (domain.View, error) {
		q := r.URL.Query()
		language := q.Get("language")
		if !q.Has("language") {
			language = "en-US"
		}
		if q.Get("plugin_unique_identifier") == "" || language == "" {
			return nil, identity.Reject(400, "invalid_param", "A plugin identifier and language are required.")
		}
		return a.Service.WebPluginReadme(r.Context(), sub, q.Get("plugin_unique_identifier"), language)
	})
	mux.HandleFunc("GET /api/connections/asset", a.Auth.WebRequired(a.connectionAsset))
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

func (a Share) connectionAsset(w http.ResponseWriter, r *http.Request) {
	user, _ := identity.Web(r.Context())
	q := r.URL.Query()
	identifier, name := q.Get("plugin_unique_identifier"), q.Get("file_name")
	if identifier == "" || name == "" {
		httpserver.WriteError(w, 400, "invalid_param", "A plugin identifier and file name are required.")
		return
	}
	data, err := a.Service.WebPluginAsset(r.Context(), user, identifier, name)
	if err != nil {
		a.Auth.WebError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
