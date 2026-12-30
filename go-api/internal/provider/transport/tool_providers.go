package transport

import (
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) catalogPlugins(r *http.Request, sc domain.Scope) ([]domain.ToolProvider, map[domain.ID]domain.ToolCredential, error) {
	tools, err := a.Service.Daemon.ToolProviders(r.Context(), sc.Tenant)
	if err != nil {
		return nil, nil, err
	}
	list := make([]domain.ToolProvider, 0, len(tools))
	ids := make([]domain.ID, 0, len(tools))
	for _, p := range tools {
		if a.Service.ShowBuiltin(p.ID.String()) {
			list = append(list, p)
			ids = append(ids, p.ID)
		}
	}
	saved, err := a.Service.Store.ToolDefaults(r.Context(), sc, ids)
	return list, saved, err
}

func (a API) toolProviders(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	kind := q.Get("type")
	if q.Has("type") {
		switch kind {
		case "builtin", "model", "api", "workflow", "mcp":
		default:
			return identity.Reject(422, "unprocessable_entity", "Invalid tool provider type")
		}
	}
	rows := []object{}
	if kind == "" || kind == "builtin" {
		rows = a.bundledViews(domain.PluginList{}, false)
		tools, saved, err := a.catalogPlugins(r, sc)
		if err != nil {
			return err
		}
		for _, p := range tools {
			cred, ok := saved[p.ID]
			rows = append(rows, a.builtinSummary(sc.Tenant, p, cred.Kind, ok))
		}
	}
	for _, source := range []string{"api", "workflow", "mcp"} {
		if kind != "" && kind != source {
			continue
		}
		summary, err := a.Service.StoredProviderSummaries(r.Context(), sc, source)
		if err != nil {
			return err
		}
		rows = append(rows, summary...)
	}
	return pluginReply(w, "", rows, nil)
}
