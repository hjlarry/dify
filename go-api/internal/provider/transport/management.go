package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func (a API) plugins(mux *http.ServeMux) {
	a.handle(mux, "GET", "plugin/parameters/dynamic-options", "plugin_model_config", a.dynamicOptions)
	a.handle(mux, "POST", "plugin/parameters/dynamic-options-with-credentials", "credential_manage", a.dynamicOptions)
	a.handle(mux, "GET", "plugin/auto-upgrade/fetch", "", a.upgradeSettings)
	a.handle(mux, "POST", "plugin/auto-upgrade/change", "plugin_preferences", a.upgradeSettings)
	a.handle(mux, "POST", "plugin/auto-upgrade/exclude", "", a.excludeUpgrade)
	for _, path := range []string{"list", "installed-ids", "permission/fetch", "readme"} {
		a.handle(mux, "GET", "plugin/"+path, "", a.pluginList)
	}
	// ServeMux cannot rank {category}/list against tasks/{task}. Keep the
	// literal tasks route more specific and admit only list here.
	categoryList := a.protected("", a.pluginList)
	mux.HandleFunc("GET "+prefix+"plugin/{category}/{op}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("op") != "list" {
			http.NotFound(w, r)
			return
		}
		categoryList(w, r)
	})
	a.handle(mux, "POST", "plugin/list/installations/ids", "", a.pluginList)
	a.handle(mux, "POST", "plugin/list/latest-versions", "", a.pluginList)
	a.handle(mux, "POST", "plugin/permission/change", "", a.pluginList)
	for _, path := range []string{"uninstall", "upload/pkg", "upload/github", "upload/bundle", "install/pkg", "install/github", "install/marketplace", "upgrade/marketplace", "upgrade/github", "tasks/{task}/delete", "tasks/{task}/delete/{identifier...}", "tasks/delete_all"} {
		a.handle(mux, "POST", "plugin/"+path, "", a.pluginAction)
	}
	for _, path := range []string{"marketplace/pkg", "fetch-manifest", "tasks", "tasks/{task}", "debugging-key"} {
		a.handle(mux, "GET", "plugin/"+path, "", a.pluginAction)
	}
}

func page(r *http.Request) (domain.PluginList, error) {
	q := r.URL.Query()
	p := domain.PluginList{Page: 1, Size: 256, Search: q.Get("query"), Tags: q["tags"], Language: q.Get("language")}
	if q.Has("page") {
		p.Page, _ = strconv.Atoi(q.Get("page"))
	}
	if q.Has("page_size") {
		p.Size, _ = strconv.Atoi(q.Get("page_size"))
	}
	if p.Page < 1 || p.Size < 1 || p.Size > 256 || len(p.Tags) > 128 || utf8.RuneCountInString(p.Search) > 256 {
		return p, domain.ErrInvalid
	}
	switch p.Language {
	case "":
		p.Language = "en_US"
	case "en_US", "zh_Hans", "ja_JP", "pt_BR":
	default:
		return p, domain.ErrInvalid
	}
	return p, nil
}
func pluginReply(w http.ResponseWriter, key string, result any, err error) error {
	if err != nil {
		return err
	}
	if key != "" {
		result = object{key: result}
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) pluginList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	path := strings.TrimPrefix(r.URL.Path, prefix+"plugin/")
	switch path {
	case "readme":
		q := r.URL.Query()
		identifier, language := q.Get("plugin_unique_identifier"), q.Get("language")
		if !q.Has("language") {
			language = "en-US"
		}
		if identifier == "" {
			httpserver.MissingFields(w, "plugin_unique_identifier")
			return nil
		}
		text, err := a.Service.Daemon.Readme(ctx, sc.Tenant, identifier, language)
		return pluginReply(w, "readme", text, err)
	case "permission/fetch":
		p, err := a.Service.Store.Permissions(ctx, sc.Tenant)
		return pluginReply(w, "", p, err)
	case "permission/change":
		var p domain.PluginPermissions
		if !httpserver.DecodeJSON(w, r, &p, bodyLimit) {
			return nil
		}
		return pluginReply(w, "success", true, a.Service.ChangePermissions(ctx, sc, p))
	case "installed-ids":
		category := r.URL.Query().Get("category")
		if !domain.ValidCategory(category) {
			return domain.ErrInvalid
		}
		ids, err := a.Service.Daemon.Installed(ctx, sc.Tenant, category)
		return pluginReply(w, "plugin_ids", ids, err)
	case "list/installations/ids", "list/latest-versions":
		var in struct {
			IDs []string `json:"plugin_ids"`
		}
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		if in.IDs == nil || len(in.IDs) > 256 {
			return domain.ErrInvalid
		}
		for _, id := range in.IDs {
			if !domain.ValidPluginID(id) {
				return domain.ErrInvalid
			}
		}
		if path == "list/latest-versions" {
			return pluginReply(w, "versions", a.Service.LatestVersions(ctx, in.IDs), nil)
		}
		out, err := a.Service.Daemon.ByPluginIDs(ctx, sc.Tenant, in.IDs)
		return pluginReply(w, "plugins", out, err)
	}
	filter, err := page(r)
	if err != nil {
		return err
	}
	if path != "list" {
		filter.Category = r.PathValue("category")
		if !domain.ValidCategory(filter.Category) {
			return domain.ErrInvalid
		}
	}
	out, err := a.Service.Daemon.Plugins(ctx, sc.Tenant, filter)
	if filter.Category != "" {
		builtins := []object{}
		if filter.Category == "tool" {
			builtins = a.bundledViews(filter, false)
		}
		return pluginReply(w, "", object{"plugins": out.List, "has_more": out.HasMore, "builtin_tools": builtins}, err)
	}
	return pluginReply(w, "", object{"plugins": out.List, "total": out.Total}, err)
}

func (a API) pluginAction(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	path := strings.TrimPrefix(r.URL.Path, prefix+"plugin/")
	scene := "plugin_install"
	if path == "debugging-key" {
		scene = "plugin_debug"
	} else if path == "uninstall" {
		scene = "plugin_delete"
	} else if strings.HasPrefix(path, "upgrade/") {
		scene = "plugin_model_config"
	}
	if _, err := a.Service.CheckPlugin(ctx, sc, scene); err != nil {
		return err
	}
	if path == "debugging-key" || strings.HasPrefix(path, "upload/") || path == "install/pkg" || path == "install/github" || path == "upgrade/github" {
		if err := a.Service.AllowLocalPackage(ctx, sc); err != nil {
			return err
		}
	}
	switch path {
	case "debugging-key":
		key, err := a.Service.Daemon.DebuggingKey(ctx, sc.Tenant)
		cfg := a.Service.Auth.Config
		w.Header().Set("Cache-Control", "no-store")
		return pluginReply(w, "", object{"key": key, "host": cfg.PluginRemoteHost, "port": cfg.PluginRemotePort}, err)
	case "uninstall":
		var in usecase.Uninstall
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		removed, err := a.Service.Uninstall(ctx, sc, in)
		return pluginReply(w, "success", removed, err)
	case "upload/pkg", "upload/bundle":
		bundle := path == "upload/bundle"
		limit := a.Service.UploadLimit(bundle)
		r.Body = http.MaxBytesReader(w, r.Body, int64(limit)+(1<<20))
		reader, err := r.MultipartReader()
		if err != nil {
			return domain.ErrInvalid
		}
		for {
			part, err := reader.NextPart()
			if err != nil {
				return domain.ErrInvalid
			}
			if part.FormName() != strings.TrimPrefix(path, "upload/") || part.FileName() == "" {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
			if err != nil || len(data) > limit {
				return domain.ErrInvalid
			}
			out, err := a.Service.Upload(ctx, sc, data, nil, bundle)
			return pluginReply(w, "", out, err)
		}
	case "upload/github":
		var release domain.Release
		if !httpserver.DecodeJSON(w, r, &release, bodyLimit) {
			return nil
		}
		out, err := a.Service.Upload(ctx, sc, nil, &release, false)
		return pluginReply(w, "", out, err)
	case "install/pkg", "install/github", "install/marketplace", "upgrade/marketplace", "upgrade/github":
		var in usecase.Install
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		op, source, _ := strings.Cut(path, "/")
		if source == "pkg" {
			source = "package"
		}
		out, err := a.Service.Install(ctx, sc, source, op == "upgrade", in)
		return pluginReply(w, "", out, err)
	case "marketplace/pkg", "fetch-manifest":
		id := r.URL.Query().Get("plugin_unique_identifier")
		if !domain.ValidIdentifier(id) {
			return domain.ErrInvalid
		}
		if path == "marketplace/pkg" {
			out, err := a.Service.MarketplaceManifest(ctx, sc, id)
			return pluginReply(w, "manifest", out, err)
		}
		out, err := a.Service.Daemon.Manifest(ctx, sc.Tenant, id)
		return pluginReply(w, "manifest", out, err)
	case "tasks":
		p, err := page(r)
		if err != nil {
			return err
		}
		tasks, err := a.Service.Daemon.Tasks(ctx, sc.Tenant, p.Page, p.Size)
		return pluginReply(w, "tasks", tasks, err)
	}
	id := r.PathValue("task")
	if r.Method == "GET" {
		out, err := a.Service.Daemon.Task(ctx, sc.Tenant, id)
		return pluginReply(w, "task", out, err)
	}
	ok, err := a.Service.Daemon.DeleteTask(ctx, sc.Tenant, id, r.PathValue("identifier"))
	return pluginReply(w, "success", ok, err)
}

func (a API) upgradeSettings(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if r.Method == "GET" {
		category := r.URL.Query().Get("category")
		if !domain.ValidCategory(category) {
			return domain.ErrInvalid
		}
		policy, err := a.Service.Store.PluginAutoUpgrade(r.Context(), sc.Tenant, category)
		return pluginReply(w, "", object{"category": category, "auto_upgrade": policy}, err)
	}
	var in struct {
		Category string          `json:"category"`
		Policy   json.RawMessage `json:"auto_upgrade"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	policy := &domain.UpgradeSettings{Setting: "fix_only", Mode: "exclude", Exclude: []string{}, Include: []string{}}
	if json.Unmarshal(in.Policy, &policy) != nil || policy == nil {
		return domain.ErrInvalid
	}
	err := a.Service.Store.SavePluginAutoUpgrade(r.Context(), sc.Tenant, in.Category, *policy)
	return pluginReply(w, "success", true, err)
}

func (a API) excludeUpgrade(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if a.Service.Auth.Config.RBACEnabled {
		if _, err := a.Service.Authorize(r.Context(), "plugin_preferences"); err != nil {
			return err
		}
	}
	var in struct {
		Category string `json:"category"`
		ID       string `json:"plugin_id"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	err := a.Service.Store.ExcludePluginUpgrade(r.Context(), sc.Tenant, in.Category, in.ID)
	return pluginReply(w, "success", true, err)
}
