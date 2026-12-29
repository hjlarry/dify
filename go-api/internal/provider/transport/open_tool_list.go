package transport

import (
	"cmp"
	"maps"
	"net/http"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) openBuiltinTools(r *http.Request, sc domain.Scope) ([]object, error) {
	only := r.URL.Query().Get("provider")
	rows, err := a.localCatalog(r, sc, only)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		row["plugin_unique_identifier"] = nil
	}
	if domain.IsBundled(only) {
		return rows, nil
	}
	tools, err := a.Service.Daemon.ToolProviders(r.Context(), sc.Tenant)
	if err != nil {
		return nil, err
	}
	ids := make([]domain.ID, len(tools))
	for i, t := range tools {
		ids[i] = t.ID
	}
	saved, err := a.Service.Store.ToolDefaults(r.Context(), sc, ids)
	if err != nil {
		return nil, err
	}
	for _, p := range tools {
		if !a.showBuiltin(p.ID.String()) {
			continue
		}
		meta, _ := p.Declaration["identity"].(object)
		_, ready := saved[p.ID]
		rows = append(rows, object{"id": p.ID.String(), "name": p.ID.String(), "type": "builtin", "label": meta["label"],
			"is_team_authorization": ready || len(toolCredentialTypes(p)) == 0,
			"plugin_id":             p.ID.Plugin, "plugin_unique_identifier": p.Identifier, "tools": toolList(p)})
	}
	return rows, nil
}

// Plugin JSON arrays and stored provider definitions arrive in different
// Go representations, but share the same public parameter schema.
func toolObjects(raw any) []object {
	if values, ok := raw.([]object); ok {
		return values
	}
	values, _ := raw.([]any)
	items := make([]object, 0, len(values))
	for _, v := range values {
		if o, ok := v.(object); ok {
			items = append(items, o)
		}
	}
	return items
}

func openToolRow(p, tool object, lang string) object {
	name, _ := tool["name"].(string)
	label, _ := localized(tool["label"], lang).(string)
	label = cmp.Or(label, name)
	id, _ := p["id"].(string)
	server, _ := p["server_identifier"].(string)
	params := []object{}
	inputs, settings := object{}, object{}
	for _, field := range toolObjects(tool["parameters"]) {
		key, _ := field["name"].(string)
		options := []string{}
		for _, opt := range toolObjects(field["options"]) {
			if value, ok := opt["value"].(string); ok {
				options = append(options, value)
			}
		}
		form, _ := field["form"].(string)
		form = cmp.Or(form, "llm")
		params = append(params, object{
			"name": key, "label": localized(field["label"], lang), "type": field["type"], "form": form, "required": field["required"] == true,
			"default": field["default"], "options": options, "min": field["min"], "max": field["max"], "llm_description": field["llm_description"],
		})
		binding := object{"type": "constant", "value": field["default"]}
		switch form {
		case "llm":
			inputs[key] = binding
		case "form":
			settings[key] = binding
		}
	}
	node := object{"type": "tool", "title": label, "provider_type": p["type"], "provider_id": cmp.Or(server, id), "provider_name": p["name"],
		"plugin_id": p["plugin_id"], "plugin_unique_identifier": p["plugin_unique_identifier"], "tool_name": name, "tool_label": label,
		"tool_node_version": "2", "tool_parameters": inputs, "tool_configurations": settings}
	return object{"provider": id, "provider_type": p["type"], "provider_label": localized(p["label"], lang), "configured": p["is_team_authorization"],
		"name": name, "label": label, "description": localized(tool["description"], lang), "parameters": params, "node_data": node}
}

func (a API) openToolList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true, "provider", "provider_type", "query")
	if !ok {
		return nil
	}
	q := r.URL.Query()
	sources := []string{"builtin", "workflow", "api", "mcp"}
	if q.Has("provider_type") {
		kind := q.Get("provider_type")
		if !slices.Contains(sources, kind) {
			httpserver.ValidationFailed(w, httpserver.InvalidInput{Type: "enum", Loc: []any{"provider_type"}, Message: "Input should be 'builtin', 'workflow', 'api' or 'mcp'"})
			return nil
		}
		sources = []string{kind}
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	rows := []object{}
	for _, source := range sources {
		var providers []object
		if source == "builtin" {
			providers, err = a.openBuiltinTools(r, sc)
		} else {
			providers, err = a.Service.StoredTools(r.Context(), sc, source, false)
		}
		if err != nil {
			return err
		}
		for _, p := range providers {
			if q.Has("provider") && p["id"] != q.Get("provider") {
				continue
			}
			for _, tool := range toolObjects(p["tools"]) {
				row := openToolRow(p, tool, lang)
				if matches(q.Get("query"), row["name"], row["label"], row["provider"], row["provider_label"]) {
					rows = append(rows, row)
				}
			}
		}
	}
	slices.SortStableFunc(rows, func(a, b object) int {
		return cmp.Or(cmp.Compare(a["provider"].(string), b["provider"].(string)), cmp.Compare(a["name"].(string), b["name"].(string)))
	})
	start, end := page.Bounds(len(rows))
	unready := map[string]bool{}
	for _, row := range rows[start:end] {
		if row["configured"] != true && row["provider_type"] == "builtin" {
			unready[row["provider"].(string)] = true
		}
	}
	hints := []object{}
	for _, id := range slices.Sorted(maps.Keys(unready)) {
		hints = append(hints, object{"op": "describe.tool_provider", "summary": "Set up this provider to use its tools", "input": object{"workspace_id": sc.Tenant, "provider": id}, "form": nil})
	}
	httpserver.WriteJSON(w, 200, object{"page": page.Page, "limit": page.Limit, "has_more": end < len(rows), "total": len(rows), "hints": hints, "data": rows[start:end]})
	return nil
}
