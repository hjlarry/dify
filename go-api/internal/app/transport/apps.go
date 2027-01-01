package transport

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	uploads "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const (
	prefix     = "/console/api"
	dslVersion = domain.DSLVersion
	bodyLimit  = 16 << 20
)

type API struct {
	Files    uploads.Files
	MCP      usecase.MCP
	Service  *usecase.Service
	Required func(http.HandlerFunc) http.HandlerFunc
}

type action func(http.ResponseWriter, *http.Request, domain.Scope) error

func fail(w http.ResponseWriter, err error) {
	var rejection *identity.Rejection
	if errors.As(err, &rejection) {
		httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
		return
	}
	httpserver.WriteError(w, 503, "service_unavailable", "Service temporarily unavailable.")
}

func (a API) handle(mux *http.ServeMux, method, path, scene string, admin bool, fn action) {
	mux.HandleFunc(method+" "+prefix+path, a.Required(func(w http.ResponseWriter, r *http.Request) {
		if raw := r.PathValue("agent"); raw != "" {
			agent, err := uuid.Parse(raw)
			if err != nil {
				fail(w, domain.ErrAgentMissing)
				return
			}
			// Revision scopes and candidate receipts use the canonical UUID string.
			r.SetPathValue("agent", agent.String())
		}
		id := r.PathValue("app")
		if id != "" && uuid.Validate(id) != nil {
			fail(w, domain.ErrMissing)
			return
		}
		scope, err := a.Service.Authorize(r.Context(), id, scene, admin)
		if err == nil {
			err = fn(w, r, scope)
		}
		if err != nil {
			fail(w, err)
		}
	}))
}

func (a API) layoutScene() string {
	if a.Service.Auth.Config.RBACEnabled {
		return "app_view_layout"
	}
	return ""
}

func canEdit(r *http.Request) bool {
	user, ok := identity.Console(r.Context())
	return ok && (user.Role == "owner" || user.Role == "admin" || user.Role == "editor")
}

func (a API) Register(mux *http.ServeMux) {
	a.roster(mux)
	a.exportResults(mux)
	a.registerArchives(mux)
	a.statistics(mux)
	a.tracing(mux)
	a.identitySearch(mux)
	a.handle(mux, "POST", "/apps/{app}/convert-to-workflow", "app_edit", false, a.convertChat)
	a.handle(mux, "POST", "/apps/{app}/model-config", "app_view_layout", false, a.modelConfig)
	a.handle(mux, "GET", "/apps/{app}/chat-conversations", "app_view_layout", false, a.chatLog)
	a.handle(mux, "GET", "/apps/{app}/chat-conversations/{conversation}", "app_view_layout", false, a.chatLog)
	a.templates(mux)
	a.transfers(mux)
	a.workflows(mux)
	a.triggers(mux)
	a.mcp(mux)
	a.tags(mux)
	a.handle(mux, "GET", "/apps/{app}/webapp-access/subjects", "", false, a.consoleWebAccess)
	a.handle(mux, "PUT", "/apps/{app}/webapp-access", "", false, a.consoleWebAccess)
	mux.HandleFunc("GET "+prefix+"/app-dsl-version", func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, map[string]string{"app_dsl_version": dslVersion})
	})
	for _, path := range []string{"/apps", "/apps/recent", "/apps/starred"} {
		a.handle(mux, "GET", path, "", false, a.list)
	}
	a.handle(mux, "POST", "/apps", "app_create_and_management", false, a.create)
	a.handle(mux, "GET", "/apps/{app}", "", false, a.detail)
	a.handle(mux, "DELETE", "/apps/{app}", "", false, a.remove)
	a.handle(mux, "PUT", "/apps/{app}", "app_edit", false, a.update)
	for _, field := range []string{"name", "icon"} {
		a.handle(mux, "POST", "/apps/{app}/"+field, "app_edit", false, a.update)
	}
	for path, kind := range map[string]string{"site": "webapp", "site/access-token-reset": "reset", "site-enable": "webapp", "api-enable": "service_api"} {
		a.handle(mux, "POST", "/apps/{app}/"+path, "", false, a.consoleSetting(path, kind))
	}
	for _, method := range []string{"POST", "DELETE"} {
		a.handle(mux, method, "/apps/{app}/star", "", false, a.star)
	}
	a.handle(mux, "GET", "/agent/{agent}/api-access", "", false, a.agentAccess)
	a.handle(mux, "POST", "/agent/{agent}/api-enable", "", false, a.agentAccess)
	for _, path := range []string{"/apps/{app}/api-keys", "/agent/{agent}/api-keys"} {
		for _, method := range []string{"POST", "GET"} {
			a.handle(mux, method, path, "", false, a.keys)
		}
		a.handle(mux, "DELETE", path+"/{key}", "", false, a.keys)
	}
}

func integer(raw string, fallback, maximum int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 || v > maximum {
		return 0, domain.ErrInvalid
	}
	return v, nil
}
func ids(values []string) ([]string, error) {
	result := []string{}
	for _, item := range values {
		if strings.TrimSpace(item) == "" {
			continue
		}
		id, err := uuid.Parse(strings.TrimSpace(item))
		if err != nil {
			return nil, domain.ErrInvalid
		}
		result = append(result, id.String())
	}
	return result, nil
}

func appListFilter(r *http.Request) (domain.Filter, error) {
	q := r.URL.Query()
	recent := strings.HasSuffix(r.URL.Path, "/recent")
	f := domain.Filter{Mode: q.Get("mode"), Search: q.Get("name"), Sort: q.Get("sort_by"), Starred: strings.HasSuffix(r.URL.Path, "/starred")}
	if f.Mode == "" {
		f.Mode = "all"
	}
	switch f.Mode {
	case "all", "chat", "agent-chat", "workflow", "advanced-chat", "agent", "completion":
	default:
		return f, domain.ErrInvalid
	}
	switch f.Sort {
	case "", "last_modified", "recently_created", "earliest_created":
	default:
		return f, domain.ErrInvalid
	}
	var err error
	if f.Page, err = integer(q.Get("page"), 1, 99999); err != nil {
		return f, err
	}
	if recent {
		f.Limit, err = integer(q.Get("limit"), 8, 8)
	} else {
		f.Limit, err = integer(q.Get("limit"), 20, 100)
	}
	if err != nil {
		return f, err
	}
	if f.Creators, err = ids(q["creator_ids"]); err != nil {
		return f, err
	}
	if f.Tags, err = ids(q["tag_ids"]); err != nil {
		return f, err
	}
	for name, to := range map[string]*bool{"openapi_visible": &f.APIEnabled, "is_created_by_me": &f.OnlyMine} {
		if q.Has(name) {
			if *to, err = strconv.ParseBool(q.Get(name)); err != nil {
				return f, domain.ErrInvalid
			}
		}
	}
	return f, nil
}

func (a API) list(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	q := r.URL.Query()
	recent := strings.HasSuffix(r.URL.Path, "/recent")
	f, err := appListFilter(r)
	if err != nil {
		return err
	}
	if q.Has("published") {
		v, err := strconv.ParseBool(q.Get("published"))
		if err != nil {
			return domain.ErrInvalid
		}
		f.Published = &v
	}
	page, err := a.Service.Read(r.Context(), s, f)
	if err != nil {
		return err
	}
	if err := a.prepareIcons(r, s.Tenant, page.Data); err != nil {
		return err
	}
	if recent {
		for _, item := range page.Data {
			for k := range item {
				switch k {
				case "id", "name", "icon", "icon_url", "icon_type", "icon_background", "mode", "author_name", "updated_at", "permission_keys", "maintainer":
				default:
					delete(item, k)
				}
			}
		}
		httpserver.WriteJSON(w, 200, domain.View{"data": page.Data})
	} else {
		httpserver.WriteJSON(w, 200, page)
	}
	return nil
}

func (a API) appURLs(r *http.Request) (string, string) {
	cfg := a.Service.Auth.Config
	base := httpserver.RequestOrigin(r)
	api, web := strings.TrimRight(cfg.ServiceAPIURL, "/"), cfg.AppWebURL
	if api == "" {
		api = base
	}
	if web == "" {
		web = base
	}
	return strings.TrimSuffix(api, "/v1") + "/v1", web
}

func (a API) writeDetail(w http.ResponseWriter, r *http.Request, s domain.Scope, status int) error {
	app, err := a.Service.Detail(r.Context(), s)
	if err != nil {
		return err
	}
	if err := a.prepareDetail(r, s.Tenant, app); err != nil {
		return err
	}
	if r.Method == "POST" && status == 200 {
		for _, k := range []string{"api_base_url", "icon_type", "max_active_requests", "deleted_tools", "site", "bound_agent_id", "app_id"} {
			delete(app, k)
		}
	}
	httpserver.WriteJSON(w, status, app)
	return nil
}

func (a API) detail(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	return a.writeDetail(w, r, s, 200)
}

func (a API) create(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var in domain.Metadata
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	in.AnswerIcon = false
	in.MaxActive = nil
	id, err := a.Service.Create(r.Context(), s, in, nil)
	if err != nil {
		return err
	}
	s.App = id
	return a.writeDetail(w, r, s, 201)
}

func (a API) update(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var in domain.Metadata
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	var change domain.Patch
	switch {
	case r.Method == "PUT":
		if err := in.Validate(false); err != nil {
			return err
		}
		change = fullPatch(in)
	case strings.HasSuffix(r.URL.Path, "/name"):
		if in.Name == "" || utf8.RuneCountInString(in.Name) > 255 {
			return domain.ErrInvalid
		}
		change.Name = &in.Name
	case strings.HasSuffix(r.URL.Path, "/icon"):
		change = domain.Patch{UpdateIcon: true, IconType: in.IconType, Icon: in.Icon, IconBackground: in.IconBackground}
	}
	if err := a.Service.Apps.Update(r.Context(), s, change); err != nil {
		return err
	}
	return a.detail(w, r, s)
}

func (a API) remove(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	access, err := a.Service.ConsoleSetting(r.Context(), s, "delete", true)
	if err != nil {
		return err
	}
	s.Agent = access.AgentID
	if err := a.Service.Delete(r.Context(), s); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (a API) star(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if _, err := a.Service.Detail(r.Context(), s); err != nil {
		return err
	}
	if err := a.Service.Apps.Star(r.Context(), s, r.Method == "POST"); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}

func (a API) keys(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	s, _, err := a.keyScope(r, s, keyAction(r.Method))
	if err != nil {
		return err
	}
	return a.serveKeys(w, r, s, false)
}

func (a API) serveKeys(w http.ResponseWriter, r *http.Request, s domain.Scope, open bool) error {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case "GET":
		keys, err := a.Service.Apps.Keys(r.Context(), s)
		if err != nil {
			return err
		}
		if open {
			rows := make([]domain.View, len(keys))
			for i, k := range keys {
				rows[i] = openKeyRow(k)
			}
			httpserver.WriteJSON(w, 200, domain.View{"data": rows})
		} else {
			httpserver.WriteJSON(w, 200, domain.View{"data": keys})
		}
	case "POST":
		key, err := a.Service.Apps.CreateKey(r.Context(), s)
		if err != nil {
			return err
		}
		if open {
			httpserver.WriteJSON(w, 201, openKeyRow(key))
		} else {
			httpserver.WriteJSON(w, 201, key)
		}
	case "DELETE":
		raw := r.PathValue("key")
		if open {
			raw = r.PathValue("api_key_id")
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			return domain.ErrKeyMissing
		}
		if err := a.Service.Apps.DeleteKey(r.Context(), s, id.String()); err != nil {
			return err
		}
		if open {
			httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
		} else {
			w.WriteHeader(204)
		}
	}
	return nil
}

func (a API) prepareIcons(r *http.Request, tenant string, items []domain.View) error {
	for _, item := range items {
		if err := usecase.SetIconURL(r.Context(), tenant, item, a.Files); err != nil {
			return err
		}
	}
	return nil
}

// The 1.21.1 Console requires these fields even for disabled capabilities.
// Only the final HTTP response gets the fixed values. Never load settings
// from legacy columns or carry them into drafts, exports or execution.
//
//go:embed console-model-disabled.json
var disabledModelFields []byte

func (a API) prepareDetail(r *http.Request, tenant string, app domain.View) error {
	if err := usecase.SetIconURL(r.Context(), tenant, app, a.Files); err != nil {
		return err
	}
	if model, _ := app["model_config"].(domain.View); model != nil {
		if err := json.Unmarshal(disabledModelFields, &model); err != nil {
			return err
		}
	}
	api, web := a.appURLs(r)
	app["api_base_url"] = api
	if site, _ := app["site"].(domain.View); site != nil {
		site["app_base_url"] = web
		return usecase.SetIconURL(r.Context(), tenant, site, a.Files)
	}
	return nil
}

func fullPatch(in domain.Metadata) domain.Patch {
	if in.MaxActive == nil {
		in.MaxActive = new(int32)
	}
	if in.Icon == nil {
		in.Icon = new(string)
	}
	if in.IconBackground == nil {
		in.IconBackground = new(string)
	}
	return domain.Patch{Name: &in.Name, Description: &in.Description, UpdateIcon: true, IconType: in.IconType, Icon: in.Icon, IconBackground: in.IconBackground, MaxActive: in.MaxActive, AnswerIcon: &in.AnswerIcon}
}

func (a API) modelConfig(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if !canEdit(r) {
		return domain.ErrForbidden
	}
	base, err := a.Service.Apps.ClassicRevision(r.Context(), sc)
	if err != nil {
		return err
	}
	var body map[string]any
	if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
		return nil
	}
	if err = a.Service.SaveClassicModel(r.Context(), sc, base, body); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}

func (a API) convertChat(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if !canEdit(r) {
		return domain.ErrForbidden
	}
	var raw json.RawMessage
	if !httpserver.DecodeJSON(w, r, &raw, bodyLimit) {
		return nil
	}
	var input domain.ChatConversion
	if json.Unmarshal(raw, &input) != nil {
		return identity.Reject(422, "unprocessable_entity", "Invalid workflow conversion settings.")
	}
	result, err := a.Service.ConvertChat(r.Context(), sc, input)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}
