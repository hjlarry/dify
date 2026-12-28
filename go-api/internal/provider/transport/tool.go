package transport

import (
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
	types := []string{}
	for _, kind := range []string{"api-key", "oauth2"} {
		if len(provider.Schema(kind)) != 0 {
			types = append(types, kind)
		}
	}
	if op == "info" {
		identity, _ := provider.Declaration["identity"].(object)
		return pluginReply(w, "", object{"id": id.String(), "name": id.String(), "author": identity["author"], "description": identity["description"], "label": identity["label"], "icon": identity["icon"], "type": "builtin", "plugin_id": id.Plugin, "plugin_unique_identifier": provider.Identifier, "is_team_authorization": len(rows) != 0, "allow_delete": true, "tools": toolList(provider)}, nil)
	}
	_, custom, err := a.Service.Store.ToolOAuthClient(ctx, sc.Tenant, id)
	return pluginReply(w, "", object{"supported_credential_types": types, "is_oauth_custom_client_enabled": custom, "credentials": rows}, err)
}

func toolList(p domain.ToolProvider) []object {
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
		out = append(out, object{"name": id["name"], "author": id["author"], "label": id["label"], "description": human, "parameters": row["parameters"], "labels": []string{}, "output_schema": schema})
	}
	return out
}
