package transport

import (
	"maps"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) tool(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	path := r.PathValue("toolPath")
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		return domain.ErrMissing
	}
	raw, op := path[:i], path[i+1:]
	if before, kind, ok := strings.Cut(path, "/credential/schema/"); ok {
		raw, op = before, "schema/"+kind
	} else if before, ok := strings.CutSuffix(path, "/credential/info"); ok {
		raw, op = before, "credential/info"
	}
	if p, ok := domain.BundledProvider(raw); ok {
		return a.localTool(w, r, sc, p, op)
	}
	id, err := domain.ToolID(raw)
	if err != nil {
		return err
	}
	if r.Method == "POST" {
		var in struct {
			ID          string             `json:"id"`
			Credential  string             `json:"credential_id"`
			Name        string             `json:"name"`
			Kind        string             `json:"type"`
			Visibility  string             `json:"visibility"`
			Credentials domain.Credentials `json:"credentials"`
		}
		e := domain.Edit{Target: domain.Target{Provider: id}}
		scene := "credential_manage"
		switch op {
		case "add":
			e.Action = domain.Create
			scene = "credential_create"
		case "update":
			e.Action = domain.Update
		case "delete":
			e.Action = domain.Remove
		case "default-credential":
			e.Action = domain.Activate
			scene = "credential_use"
		default:
			return domain.ErrMissing
		}
		if _, err := a.Service.Authorize(ctx, scene); err != nil {
			return err
		}
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		if op == "add" && in.Kind != "api-key" && in.Kind != "api_key" {
			return domain.ErrInvalid
		}
		e.ID, e.Name = in.Credential, in.Name
		if op == "default-credential" {
			e.ID = in.ID
		}
		saved, err := a.Service.SaveTool(ctx, sc, e, in.Visibility, in.Credentials)
		if err != nil {
			return err
		}
		result := object{"result": "success"}
		if op == "add" {
			result["id"] = saved
		}
		httpserver.WriteJSON(w, 200, result)
		return nil
	}
	switch op {
	case "credentials", "credential/info", "schema/api-key", "schema/oauth2", "tools", "info":
	default:
		return domain.ErrMissing
	}
	provider, err := a.Service.Daemon.ToolProvider(ctx, sc.Tenant, id)
	if err != nil {
		return err
	}
	if kind, ok := strings.CutPrefix(op, "schema/"); ok {
		schema := provider.Schema(kind)
		if schema == nil {
			schema = []any{}
		}
		return pluginReply(w, "", schema, nil)
	}
	if op == "tools" {
		return pluginReply(w, "", toolList(provider), nil)
	}
	rows, err := a.Service.ToolCredentials(ctx, sc, provider)
	if err != nil {
		return err
	}
	if op == "credentials" {
		return pluginReply(w, "", rows, nil)
	}
	types := toolCredentialTypes(provider)
	if op == "info" {
		var masked domain.Credentials
		if len(rows) > 0 {
			masked, _ = rows[0]["credentials"].(domain.Credentials)
		}
		return pluginReply(w, "", a.builtinView(sc.Tenant, provider, masked), nil)
	}
	_, custom, err := a.Service.Store.ToolOAuthClient(ctx, sc.Tenant, id)
	return pluginReply(w, "", object{"supported_credential_types": types, "is_oauth_custom_client_enabled": custom, "credentials": rows}, err)
}

func (a API) builtinTools(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	list, err := a.Service.Daemon.ToolProviders(r.Context(), sc.Tenant)
	if err != nil {
		return err
	}
	defaults, err := a.Service.BuiltinCredentials(r.Context(), sc, list)
	if err != nil {
		return err
	}
	out, err := a.localCatalog(r, sc, "")
	if err != nil {
		return err
	}
	for _, p := range list {
		if !a.Service.ShowBuiltin(p.ID.String()) {
			continue
		}
		out = append(out, a.builtinView(sc.Tenant, p, defaults[p.ID]))
	}
	return pluginReply(w, "", out, nil)
}

func (a API) builtinView(tenant string, p domain.ToolProvider, masked domain.Credentials) object {
	v := a.builtinSummary(tenant, p, "api-key", masked != nil)
	v["tools"] = toolList(p)
	if masked != nil {
		v["team_credentials"] = masked
	}
	return v
}

func (a API) builtinSummary(tenant string, p domain.ToolProvider, kind string, saved bool) object {
	id := p.ID
	identity, _ := p.Declaration["identity"].(object)
	needs := len(p.Schema("api-key"))+len(p.Schema("oauth2")) > 0
	authorized := !needs || saved
	masked := domain.Credentials{}
	for _, v := range p.Schema(kind) {
		field, _ := v.(object)
		if key, _ := field["name"].(string); key != "" {
			masked[key] = ""
		}
	}
	dark := a.icon(tenant, identity["icon_dark"])
	if dark == nil {
		dark = ""
	}
	tags, _ := identity["tags"].([]any)
	return object{
		"id": id.String(), "name": id.String(), "type": "builtin",
		"author": identity["author"], "description": identity["description"], "label": identity["label"],
		"icon": a.icon(tenant, identity["icon"]), "icon_dark": dark,
		"plugin_id": id.Plugin, "plugin_unique_identifier": p.Identifier,
		"is_team_authorization": authorized, "allow_delete": needs, "team_credentials": masked,
		"tools": []object{}, "labels": append([]any{}, tags...),
	}
}

func toolList(p domain.ToolProvider) []object {
	identity, _ := p.Declaration["identity"].(object)
	tags, _ := identity["tags"].([]any)
	list, _ := p.Declaration["tools"].([]any)
	out := make([]object, 0, len(list))
	for _, v := range list {
		row, _ := v.(object)
		id, _ := row["identity"].(object)
		desc, _ := row["description"].(object)
		human, _ := desc["human"].(object)
		if human == nil {
			human = object{"en_US": ""}
		}
		schema, _ := row["output_schema"].(object)
		if schema == nil {
			schema = object{}
		}
		fields := domain.ToolObjects(row["parameters"])
		params := make([]any, 0, len(fields))
		for _, field := range fields {
			if field == nil {
				continue
			}
			// As in PluginParameter, absent or null options serialize as [].
			param := maps.Clone(field)
			param["options"] = domain.ToolObjects(field["options"])
			params = append(params, param)
		}
		out = append(out, object{"name": id["name"], "author": id["author"], "label": id["label"], "description": human, "parameters": params, "labels": append([]any{}, tags...), "output_schema": schema})
	}
	return out
}

func toolCredentialTypes(p domain.ToolProvider) []string {
	types := []string{}
	for _, kind := range []string{"api-key", "oauth2"} {
		if len(p.Schema(kind)) > 0 {
			types = append(types, kind)
		}
	}
	return types
}
