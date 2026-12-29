package transport

import (
	"embed"
	"net/http"
	"slices"
	"strconv"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

//go:embed icons/*.svg
var bundledIcons embed.FS

func (a API) registerBundledIcons(mux *http.ServeMux) {
	for _, name := range domain.BundledNames() {
		body, err := bundledIcons.ReadFile("icons/" + name + ".svg")
		if err != nil {
			panic(err)
		}
		mux.HandleFunc("GET "+prefix+"tool-provider/builtin/"+name+"/icon", func(w http.ResponseWriter, r *http.Request) {
			ready, err := a.Service.Auth.Installed(r.Context())
			if err != nil {
				failure(w, err)
				return
			}
			if !ready {
				failure(w, identity.ErrNotSetup)
				return
			}
			h := w.Header()
			h.Set("Content-Type", "image/svg+xml")
			h.Set("Cache-Control", "public, max-age="+strconv.Itoa(a.Service.Auth.Config.ToolIconCacheSeconds))
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			_, _ = w.Write(body)
		})
	}
}

func (a API) showBuiltin(name string) bool {
	cfg := a.Service.Auth.Config
	return !slices.Contains(cfg.ToolExcludes, name) && (len(cfg.ToolIncludes) == 0 || slices.Contains(cfg.ToolIncludes, name))
}

func (a API) bundledView(p domain.ToolProvider, includeTools bool) object {
	ident, _ := p.Declaration["identity"].(object)
	tools := []object{}
	if includeTools {
		tools = toolList(p)
	}
	name := p.ID.Name
	return object{"type": "builtin", "id": name, "name": name, "plugin_id": nil, "plugin_unique_identifier": "",
		"author": ident["author"], "description": ident["description"], "label": ident["label"], "labels": ident["tags"],
		"icon": strings.TrimRight(a.Service.Auth.Config.ConsoleAPIURL, "/") + prefix + "tool-provider/builtin/" + name + "/icon", "icon_dark": "",
		"is_team_authorization": true, "allow_delete": false, "team_credentials": object{}, "tools": tools}
}

func (a API) bundledViews(filter domain.PluginList, includeTools bool) []object {
	rows := []object{}
	for _, name := range domain.BundledNames() {
		if !a.showBuiltin(name) {
			continue
		}
		p, _ := domain.BundledProvider(name)
		view := a.bundledView(p, includeTools)
		tags, _ := view["labels"].([]any)
		if len(filter.Tags) > 0 && !slices.ContainsFunc(tags, func(raw any) bool { tag, _ := raw.(string); return slices.Contains(filter.Tags, tag) }) {
			continue
		}
		if !matches(filter.Search, name, localized(view["label"], filter.Language), localized(view["description"], filter.Language)) {
			continue
		}
		rows = append(rows, view)
	}
	return rows
}

func (a API) localCatalog(r *http.Request, sc domain.Scope, only string) ([]object, error) {
	views := a.bundledViews(domain.PluginList{}, true)
	rows := make([]object, 0, len(views))
	for _, view := range views {
		if only != "" && view["id"] != only {
			continue
		}
		if view["id"] == "audio" {
			if err := a.Service.AudioParameters(r.Context(), sc, domain.ToolObjects(view["tools"])); err != nil {
				return nil, err
			}
		}
		rows = append(rows, view)
	}
	return rows, nil
}

func (a API) localTool(w http.ResponseWriter, r *http.Request, sc domain.Scope, p domain.ToolProvider, op string) error {
	if r.Method != http.MethodGet {
		return domain.ErrInvalid
	}
	switch op {
	case "tools":
		tools := toolList(p)
		if p.ID.Name == "audio" {
			if err := a.Service.AudioParameters(r.Context(), sc, tools); err != nil {
				return err
			}
		}
		return pluginReply(w, "", tools, nil)
	case "schema/api-key", "schema/oauth2", "credentials":
		return pluginReply(w, "", []any{}, nil)
	case "credential/info":
		return pluginReply(w, "", object{"supported_credential_types": []string{}, "is_oauth_custom_client_enabled": false, "credentials": []object{}}, nil)
	case "info":
		return identity.Reject(400, "invalid_param", "you have not added provider "+p.ID.Name)
	}
	return domain.ErrMissing
}
