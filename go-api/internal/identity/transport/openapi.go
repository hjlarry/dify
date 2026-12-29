package transport

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const catalogHeader = "X-Dify-Catalog"

// This subset is checked offline against the 1.21.1 app's real catalog.
// It is also the route table: no advertised operation may lack a handler.
//
//go:embed openapi.json
var catalogSource []byte

type OpenAPI struct {
	Console
	document    []byte
	fingerprint string
	routes      map[string]http.HandlerFunc
}

func NewOpenAPI(c Console) *OpenAPI {
	var buf bytes.Buffer
	if err := json.Compact(&buf, catalogSource); err != nil {
		panic(err)
	}
	digest := sha256.Sum256(buf.Bytes())
	o := &OpenAPI{Console: c, document: buf.Bytes(), fingerprint: hex.EncodeToString(digest[:]), routes: map[string]http.HandlerFunc{}}
	o.Handle("describe.account", domain.OpenPolicy{Personal: true}, o.openAccount)
	o.Handle("get.workspace", domain.OpenPolicy{Personal: true, Resource: true}, o.openWorkspaces)
	o.Handle("describe.workspace", domain.OpenPolicy{Personal: true}, o.openWorkspace)
	return o
}

// Stamp also covers preflight requests and errors outside the mux.
func (o *OpenAPI) Stamp(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !o.Auth.Config.DisableOpenAPI && strings.HasPrefix(r.URL.Path, "/openapi/v1/") {
			w.Header().Set(catalogHeader, o.fingerprint)
		}
		next.ServeHTTP(w, r)
	})
}

func (o *OpenAPI) Register(mux *http.ServeMux) {
	if o.Auth.Config.DisableOpenAPI {
		return
	}
	mux.HandleFunc("GET /openapi/v1/_health", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /openapi/v1/_version", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, struct {
			Version string `json:"version"`
			Edition string `json:"edition"`
		}{"1.21.1", o.Auth.Config.Edition})
	})
	mux.HandleFunc("GET /openapi/v1/_catalog", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(o.document)
	})
	var catalog struct {
		Ops map[string]struct{ Method, Path string }
	}
	if err := json.Unmarshal(o.document, &catalog); err != nil {
		panic(err)
	}
	if len(catalog.Ops) != len(o.routes) {
		panic("OpenAPI catalog and handlers disagree")
	}
	for name, op := range catalog.Ops {
		if o.routes[name] == nil || !strings.HasPrefix(op.Path, "/openapi/v1/") {
			panic("invalid OpenAPI operation " + name)
		}
		mux.HandleFunc(op.Method+" "+op.Path, o.routes[name])
	}
}

func (o *OpenAPI) Handle(name string, policy domain.OpenPolicy, next func(http.ResponseWriter, *http.Request, domain.OpenCaller)) {
	if next == nil || o.routes[name] != nil {
		panic("invalid OpenAPI handler " + name)
	}
	o.routes[name] = func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			token = ""
		}
		caller, err := o.Auth.OpenBearer(r.Context(), strings.TrimSpace(token))
		if err != nil {
			var limit domain.BearerLimit
			if errors.As(err, &limit) {
				w.Header().Set("Retry-After", strconv.Itoa(limit.RetryAfter))
				httpserver.WriteError(w, 429, "too_many_requests", limit.Error())
			} else {
				WriteError(w, err)
			}
			return
		}
		if caller.Key != nil && !policy.Resource {
			httpserver.WriteError(w, 403, "forbidden", "unsupported_token_type")
			return
		}
		if values := r.Header.Values(catalogHeader); len(values) != 0 && (len(values) != 1 || values[0] != o.fingerprint) {
			httpserver.WriteJSON(w, 412, map[string]any{"code": "catalog_stale", "message": "The request was built from a catalog that is not this server's current catalog.", "status": 412, "hint": "GET /openapi/v1/_catalog, rebuild the request from it, and send its sha256 in X-Dify-Catalog."})
			return
		}
		if caller.Personal != nil && !policy.Personal {
			httpserver.WriteError(w, 403, "forbidden", "personal_access_token_not_supported")
			return
		}
		if caller.Key != nil {
			tenant := r.PathValue("workspace_id")
			if tenant == "" {
				tenant = r.URL.Query().Get("workspace_id")
			}
			grant, err := o.Auth.Accounts.AuthorizeKey(r.Context(), *caller.Key, tenant, r.PathValue("app_id"))
			if err != nil {
				WriteError(w, err)
				return
			}
			caller.Resource = &grant
		}
		next(w, r, caller)
	}
}
