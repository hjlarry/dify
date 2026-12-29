package transport

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterOpenAPI(handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	handle("get.console_app", identity.OpenPolicy{Personal: true, Resource: true, Grant: true, AppDiscovery: true, External: true}, a.openApps)
	handle("describe.console_app", identity.OpenPolicy{Personal: true, Resource: true, Grant: true, External: true, App: identity.DescribeApp}, a.describeOpenApp)
	discover := identity.OpenPolicy{Personal: true, Resource: true, Grant: true, External: true}
	handle("get.node_type", discover, openNodeTypes)
	handle("describe.node_type", discover, openNodeTypes)
	imports := identity.OpenPolicy{Personal: true, Grant: true, Workspace: true, WriteGrant: true}
	handle("check.console_app.dsl", imports, a.workspaceDSL(a.openCheckDSL))
	handle("import.console_app.dsl", imports, a.workspaceDSL(a.openImportDSL))
	handle("confirm.console_app.dsl_import", imports, a.workspaceDSL(a.openConfirmDSL))
	author := identity.OpenPolicy{Personal: true, Grant: true, App: identity.AuthorApp}
	exportPolicy := author
	exportPolicy.WriteGrant = true
	handle("check.console_app.dependency", author, a.authorOp("dsl", a.openDependencies))
	handle("export.console_app.dsl", exportPolicy, a.authorOp("dsl", a.openExport))
	handle("restore.console_app.version", author, a.authorOp("release", a.openRestore))
	handle("publish.console_app", author, a.authorOp("release", a.openPublish))
	handle("get.console_app.version", author, a.authorOp("versions", a.openVersions))
	handle("check.console_app.release", author, a.authorOp("versions", a.openReleaseCheck))
	handle("get.console_app.env", author, a.authorOp("versions", a.openEnvironment))
	handle("set.console_app.env", author, a.authorOp("environment", a.openEnvironment))
	handle("delete.console_app.env", author, a.authorOp("environment", a.openEnvironment))
	policy := identity.OpenPolicy{Personal: true, Grant: true, App: identity.ManageApp}
	for _, mode := range []string{"workflow", "advanced-chat", "chat", "agent-chat", "agent"} {
		suffix := strings.ReplaceAll(mode, "-", "_")
		for _, kind := range []string{"app_info", "webapp"} {
			handle("describe."+kind+"."+suffix, policy, a.openSetting(kind, mode))
			handle("set."+kind+"."+suffix, policy, a.openSetting(kind, mode))
		}
	}
	handle("delete.console_app", policy, a.openDelete)
	keyPolicy := policy
	keyPolicy.WriteGrant = true
	for _, name := range []string{"get.app_api_key", "create.app_api_key", "delete.app_api_key"} {
		handle(name, keyPolicy, a.openAppKeys)
	}
	handle("describe.service_api", policy, a.openSetting("service_api", "regular"))
	handle("describe.service_api.agent", policy, a.openSetting("service_api", "agent"))
	handle("set.service_api", policy, a.openSetting("service_api", "regular"))
	handle("set.service_api.agent", policy, a.openSetting("service_api", "agent"))
	handle("reset.webapp", policy, a.openSetting("reset", "regular"))
	handle("reset.webapp.agent", policy, a.openSetting("reset", "agent"))
	for _, op := range []string{"describe.webapp_access", "set.webapp_access"} {
		handle(op, policy, a.openWebAccess("regular"))
		handle(op+".agent", policy, a.openWebAccess("agent"))
	}
}

func openTime(t time.Time) string {
	format := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		format += ".000000"
	}
	return t.UTC().Format(format)
}

func (a API) openApps(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
	page, ok := httpserver.ParseOpenPage(w, r, 20, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := domain.OpenAppsFilter{Page: page.Page, Limit: page.Limit, Mode: q.Get("mode"), Search: q.Get("name")}
	var problems []httpserver.InvalidInput
	if q.Has("mode") {
		switch f.Mode {
		case "chat", "agent-chat", "advanced-chat", "workflow":
		default:
			problems = append(problems, httpserver.InvalidInput{Type: "enum", Loc: []any{"mode"}, Message: "Input should be 'chat', 'advanced-chat', 'workflow' or 'agent-chat'"})
		}
	}
	if utf8.RuneCountInString(f.Search) > 200 {
		problems = append(problems, httpserver.InvalidInput{Type: "string_too_long", Loc: []any{"name"}, Message: "String should have at most 200 characters"})
	}
	if len(problems) != 0 {
		httpserver.ValidationFailed(w, problems...)
		return
	}
	if id, err := uuid.Parse(f.Search); err == nil {
		f.ExactID = id.String()
	}
	apps, total, err := a.Service.OpenApps(r.Context(), caller, f)
	if err != nil {
		fail(w, err)
		return
	}
	if f.ExactID != "" && len(apps) > 0 && (caller.Workspace != nil || caller.Resource != nil) {
		page = httpserver.OpenPage{Page: 1, Limit: 1}
	}
	rows := make([]domain.View, len(apps))
	for i, item := range apps {
		rows[i] = domain.View{"id": item.ID, "name": item.Name, "mode": item.Mode, "description": item.Description,
			"updated_at": openTime(item.UpdatedAt), "workspace_id": item.Tenant, "workspace_name": item.WorkspaceName}
	}
	params := map[string]any{}
	for _, k := range []string{"mode", "name", "workspace_id"} {
		if q.Has(k) {
			params[k] = q.Get(k)
		}
	}
	page.Write(w, "get.console_app", params, total, rows)
}

func keyAction(method string) string {
	if method == "DELETE" {
		return "delete_key"
	}
	return "keys"
}

func openKeyRow(k domain.Key) domain.View {
	return domain.View{"id": k.ID, "token": k.Token, "created_at": k.Created, "last_used_at": k.LastUsed}
}

func (a API) openAppKeys(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
	scope, err := a.Service.OpenSettingScope(r.Context(), caller, keyAction(r.Method), r.Method != "GET")
	if err == nil {
		err = a.serveKeys(w, r, scope, true)
	}
	if err == domain.ErrKeyMissing {
		err = identity.Reject(404, "not_found", "API key not found")
	}
	if err != nil {
		fail(w, err)
	}
}

func (a API) openDelete(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
	scope, err := a.Service.OpenSettingScope(r.Context(), caller, "delete", true)
	if err != nil {
		fail(w, err)
		return
	}
	ctx := identity.WithConsole(r.Context(), identity.ConsoleSubject{AccountID: caller.Account, Workspace: *caller.Workspace})
	err = a.Service.Delete(ctx, scope)
	if errors.Is(err, domain.ErrDeployed) {
		httpserver.WriteJSON(w, http.StatusConflict, domain.View{"status": 409, "code": "app_in_use",
			"message": "The app is deployed, or being deployed, to one or more environments.",
			"hint":    "Undeploy it from every environment before deleting the app."})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
}
