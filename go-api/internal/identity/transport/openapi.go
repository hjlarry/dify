package transport

import (
	"bytes"
	"cmp"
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

type openOperation struct {
	Method, Path, Effect, Summary, Kind string
	Internal, Deprecated                bool
	Bind                                map[string]string
	definition                          json.RawMessage
	policy                              domain.OpenPolicy
}

type OpenAPI struct {
	ops map[string]openOperation
	Console
	document    []byte
	fingerprint string
	routes      map[string]http.HandlerFunc
	operations  *http.ServeMux
}

func NewOpenAPI(c Console) *OpenAPI {
	o := &OpenAPI{Console: c, ops: map[string]openOperation{}, routes: map[string]http.HandlerFunc{}}
	o.Handle("get.account.session", domain.OpenPolicy{}, o.openSessions)
	o.Handle("delete.account.current_session", domain.OpenPolicy{}, o.revokeSession)
	o.Handle("delete.account.session", domain.OpenPolicy{}, o.revokeSession)
	o.Handle("describe.account", domain.OpenPolicy{Personal: true}, o.openAccount)
	o.Handle("get.workspace", domain.OpenPolicy{Personal: true, Resource: true, Grant: true}, o.openWorkspaces)
	o.Handle("describe.workspace", domain.OpenPolicy{Personal: true, Grant: true, Workspace: true}, o.openWorkspace)
	o.Handle("invite.workspace.member", domain.OpenPolicy{Grant: true, Workspace: true}, o.openInviteMember)
	o.Handle("delete.workspace.member", domain.OpenPolicy{Grant: true, Workspace: true}, o.openRemoveMember)
	o.Handle("set.workspace.member_role", domain.OpenPolicy{Grant: true, Workspace: true}, o.openSetMemberRole)
	o.Handle("get.workspace.member", domain.OpenPolicy{Grant: true, Workspace: true}, o.openMembers)
	o.Handle("switch.workspace", domain.OpenPolicy{Grant: true, Workspace: true}, o.switchWorkspace)
	return o
}

// Stamp also covers preflight requests and errors outside the mux.
func (o *OpenAPI) Stamp(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Version", domain.InstalledVersion)
		w.Header().Set("X-Env", cmp.Or(o.Auth.Config.DeployEnv, "PRODUCTION"))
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
	// Only publish handlers installed in this process. Encode maps with
	// stable ordering and the same UTF-8 and separators as the source.
	var catalog struct {
		Ops map[string]json.RawMessage `json:"ops"`
	}
	if err := json.Unmarshal(catalogSource, &catalog); err != nil {
		panic(err)
	}
	for name := range catalog.Ops {
		if o.routes[name] == nil {
			delete(catalog.Ops, name)
		}
	}
	for name := range o.routes {
		def := o.ops[name]
		if err := json.Unmarshal(catalog.Ops[name], &def); err != nil {
			panic("missing OpenAPI definition " + name)
		}
		def.definition = catalog.Ops[name]
		o.ops[name] = def
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(catalog); err != nil {
		panic(err)
	}
	o.document = bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	digest := sha256.Sum256(o.document)
	o.fingerprint = hex.EncodeToString(digest[:])
	mux.HandleFunc("GET /openapi/v1/_health", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /openapi/v1/_version", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, struct {
			Version string `json:"version"`
			Edition string `json:"edition"`
		}{domain.InstalledVersion, o.Auth.Config.Edition})
	})
	mux.HandleFunc("GET /openapi/v1/_catalog", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(o.document)
	})
	o.registerOperations(mux)
	if !o.Auth.Config.DisableOpenMCP {
		// Only catalog operations can ever be dispatched by tools. Avoid
		// exposing other routes, including MCP itself, to an inner request.
		o.operations = http.NewServeMux()
		o.registerOperations(o.operations)
	}
}

func (o *OpenAPI) registerOperations(mux *http.ServeMux) {
	paths := openPaths{}
	for name, op := range o.ops {
		if o.routes[name] == nil || !strings.HasPrefix(op.Path, "/openapi/v1/") {
			panic("invalid OpenAPI operation " + name)
		}
		path, handler := op.Path, o.routes[name]
		if mux == o.operations {
			handler = checkedOperation(name, handler)
		}
		if paths.add(op, handler) {
			continue
		}
		// net/http matches a wildcard only as a whole segment. Strip
		// literal action suffixes before authorizing their resource IDs.
		if base, action, ok := strings.Cut(path, "}:"); ok {
			path = base + "}"
			param := base[strings.LastIndex(base, "{")+1:]
			next := handler
			handler = func(w http.ResponseWriter, r *http.Request) {
				id, ok := strings.CutSuffix(r.PathValue(param), ":"+action)
				if !ok || id == "" {
					http.NotFound(w, r)
					return
				}
				r.SetPathValue(param, id)
				next(w, r)
			}
		}
		mux.HandleFunc(op.Method+" "+path, handler)
	}
	paths.register(mux)
}

func (o *OpenAPI) Handle(name string, policy domain.OpenPolicy, next func(http.ResponseWriter, *http.Request, domain.OpenCaller)) {
	if next == nil || o.routes[name] != nil {
		panic("invalid OpenAPI handler " + name)
	}
	o.ops[name] = openOperation{policy: policy}
	o.routes[name] = func(w http.ResponseWriter, r *http.Request) {
		caller, err := o.Auth.OpenBearer(r.Context(), openToken(r))
		if err != nil {
			openAuthError(w, err)
			return
		}
		if caller.Key != nil && !policy.Resource || caller.External() && !policy.External {
			httpserver.WriteError(w, 403, "forbidden", "unsupported_token_type")
			return
		}
		if values := r.Header.Values(catalogHeader); len(values) != 0 && (len(values) != 1 || values[0] != o.fingerprint) {
			httpserver.WriteJSON(w, 412, map[string]any{"code": "catalog_stale", "message": "The request was built from a catalog that is not this server's current catalog.", "status": 412, "hint": "GET /openapi/v1/_catalog, rebuild the request from it, and send its sha256 in X-Dify-Catalog."})
			return
		}
		if policy.Skills && !o.Auth.Config.Skill {
			httpserver.WriteJSON(w, 503, map[string]any{"status": 503, "code": "skills_disabled", "message": "Skills are turned off on this server.", "hint": "Ask an admin to turn on Skills."})
			return
		}
		tenant := r.PathValue("workspace_id")
		if tenant == "" {
			tenant = r.URL.Query().Get("workspace_id")
		}
		if policy.AppDiscovery && tenant == "" && r.URL.Query().Has("workspace_id") {
			WriteError(w, domain.ErrOpenWorkspace)
			return
		}
		if err := o.Auth.AuthorizeOpen(r.Context(), &caller, policy, tenant, r.PathValue("app_id"), o.ops[name].Effect != "read"); err != nil {
			if errors.Is(err, domain.ErrOpenAPIDisabled) && caller.App != nil {
				op := "set.service_api"
				if caller.App.Mode == "agent" {
					op += ".agent"
				}
				httpserver.WriteJSON(w, 403, map[string]any{
					"status": 403, "code": domain.ErrOpenAPIDisabled.Code, "message": err.Error(),
					"hint":  "A workspace admin can turn it on; hints holds the op.",
					"hints": []any{map[string]any{"summary": "Turn the Service API on", "op": op, "input": map[string]any{"app_id": caller.App.AppID, "enabled": true}}},
				})
				return
			}
			if errors.Is(err, domain.ErrPrivateApp) {
				httpserver.WriteJSON(w, 403, map[string]any{
					"status": 403, "code": domain.ErrPrivateApp.Code, "message": err.Error(),
					"hint": "An editor of the app can let this login in with set.webapp_access, or set.webapp_access.agent for an agent app.",
				})
				return
			}
			if errors.Is(err, domain.ErrGrantScope) {
				base := strings.TrimRight(o.Auth.Config.ServiceAPIURL, "/")
				if base == "" {
					base = "http://" + r.Host
					if r.TLS != nil {
						base = "https://" + r.Host
					}
				}
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource`+domain.OpenAPIResource+`", scope="openapi:write", error="insufficient_scope"`)
			}
			WriteError(w, err)
			return
		}
		next(w, r, caller)
	}
}

func openToken(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func openAuthError(w http.ResponseWriter, err error) {
	var limit domain.BearerLimit
	if errors.As(err, &limit) {
		w.Header().Set("Retry-After", strconv.Itoa(limit.RetryAfter))
		httpserver.WriteError(w, 429, "too_many_requests", limit.Error())
	} else {
		WriteError(w, err)
	}
}
