package transport

import (
	"errors"
	"math"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func pluginFailure(w http.ResponseWriter, err error) error {
	var pe *domain.PluginError
	switch {
	case errors.Is(err, domain.ErrMarketplace):
		httpserver.WriteError(w, 503, "marketplace_unavailable", "The marketplace did not answer.")
	case errors.Is(err, domain.ErrInvalid), errors.As(err, &pe) && pe.ClientSide():
		httpserver.WriteError(w, 400, "bad_request", "Invalid plugin request.")
	case errors.Is(err, domain.ErrProtocol), errors.Is(err, domain.ErrDaemon), pe != nil:
		httpserver.WriteError(w, 503, "plugin_service_unavailable", "Plugin service is unavailable.")
	default:
		return err
	}
	return nil
}

func (a API) marketplaceEnabled(w http.ResponseWriter) bool {
	if a.Service.Auth.Config.Marketplace {
		return true
	}
	httpserver.WriteJSON(w, 503, object{"status": 503, "code": "marketplace_disabled", "message": "Marketplace is disabled on this server.", "hint": "Ask an admin to install the plugin."})
	return false
}

func pluginCategory(q *httpserver.OpenBody) string {
	category := q.String("category", false, 0)
	if category == nil {
		return ""
	}
	if !domain.ValidCategory(*category) {
		q.Reject("category", "enum", "Input should be 'tool', 'model', 'extension', 'agent-strategy', 'datasource' or 'trigger'")
	}
	return *category
}

func (a API) openPlugins(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := httpserver.OpenQuery(r)
	category := pluginCategory(q)
	if !q.Valid(w) {
		return nil
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	catalog, err := a.Service.PluginCatalog(r.Context(), sc.Tenant)
	if err != nil {
		return pluginFailure(w, err)
	}
	ids := make([]string, 0, len(catalog))
	rows := make([]object, 0, len(catalog))
	for _, p := range catalog {
		if category != "" && category != p.Category {
			continue
		}
		provides := object{"model_provider": nil, "tool_provider": nil}
		if p.ModelProvider != "" {
			provides["model_provider"] = p.ModelProvider
		}
		if p.ToolProvider != "" {
			provides["tool_provider"] = p.ToolProvider
		}
		ids = append(ids, p.Plugin)
		rows = append(rows, object{"plugin_id": p.Plugin, "identifier": p.Identifier, "version": p.Version, "latest_version": nil, "category": p.Category, "label": localized(p.Label, lang), "source": p.Source, "provides": provides})
	}
	latest := a.Service.LatestVersions(r.Context(), ids)
	for i, id := range ids {
		if v := latest[id]; v != nil {
			rows[i]["latest_version"] = v.Version
		}
	}
	httpserver.WriteJSON(w, 200, object{"data": rows, "hints": []object{}})
	return nil
}

func (a API) installedByID(r *http.Request, sc domain.Scope) (map[string]usecase.InstalledPlugin, error) {
	catalog, err := a.Service.PluginCatalog(r.Context(), sc.Tenant)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]usecase.InstalledPlugin, len(catalog))
	for _, p := range catalog {
		byID[p.Plugin] = p
	}
	return byID, nil
}

func (a API) openMarketplace(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := httpserver.OpenQuery(r)
	page := httpserver.OpenPage{Page: q.QueryInt("page", 1, 1, math.MaxInt), Limit: q.QueryInt("limit", 20, 1, 100)}
	query := q.StringDefault("query", "", 0)
	category := pluginCategory(q)
	if !q.Valid(w) || !a.marketplaceEnabled(w) {
		return nil
	}
	result, err := a.Service.Packages.Search(r.Context(), query, category, page.Page, page.Limit)
	if err != nil {
		return pluginFailure(w, domain.ErrMarketplace)
	}
	byID, err := a.installedByID(r, sc)
	if err != nil {
		return pluginFailure(w, err)
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	rows := make([]object, 0, len(result.Plugins))
	for _, p := range result.Plugins {
		found, installed := byID[p.PluginID]
		row := object{"plugin_id": p.PluginID, "identifier": p.Identifier, "version": p.Version, "category": p.Category,
			"label": localized(p.Label, lang), "brief": localized(p.Brief, lang), "authorized_category": p.AuthorizedCategory,
			"install_count": p.InstallCount, "installed": installed, "installed_version": nil}
		if installed {
			row["installed_version"] = found.Version
		}
		rows = append(rows, row)
	}
	params := object{"workspace_id": sc.Tenant, "query": query}
	if category != "" {
		params["category"] = category
	}
	page.Write(w, "get.marketplace.plugin", params, result.Total, rows)
	return nil
}
