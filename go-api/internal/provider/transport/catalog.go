package transport

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func agentView(p domain.AgentProvider) object {
	return object{
		"provider": p.ID.Name, "plugin_id": p.ID.Plugin, "plugin_unique_identifier": p.Identifier,
		"meta": object{"version": p.Meta["version"], "minimum_dify_version": p.Meta["minimum_dify_version"]},
		"declaration": object{
			"identity": p.Declaration["identity"], "plugin_id": p.Declaration["plugin_id"],
			"strategies": p.Declaration["strategies"],
		},
	}
}

func (a API) agents(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if path := r.PathValue("agent"); path != "" {
		id, err := domain.ParseID(path)
		if err != nil {
			return err
		}
		p, err := a.Service.Daemon.AgentProvider(r.Context(), sc.Tenant, id)
		if err != nil {
			return err
		}
		return pluginReply(w, "", agentView(p), nil)
	}
	list, err := a.Service.Daemon.AgentProviders(r.Context(), sc.Tenant)
	if err != nil {
		return err
	}
	out := make([]object, 0, len(list))
	for _, p := range list {
		out = append(out, agentView(p))
	}
	return pluginReply(w, "", out, nil)
}

func (a API) icon(tenant string, raw any) any {
	name, ok := raw.(string)
	if !ok || name == "" {
		return raw
	}
	return strings.TrimRight(a.Service.Auth.Config.ConsoleAPIURL, "/") + prefix + "plugin/icon?tenant_id=" + url.QueryEscape(tenant) + "&filename=" + url.QueryEscape(name)
}

func (a API) triggerView(tenant string, p domain.TriggerProvider) object {
	d := p.Declaration
	ident, _ := d["identity"].(object)
	methods := []string{"MANUAL"}
	ctor, _ := d["subscription_constructor"].(object)
	if oauth, _ := ctor["oauth_schema"].(object); oauth != nil {
		methods = append(methods, "OAUTH")
	}
	if creds, _ := ctor["credentials_schema"].([]any); len(creds) > 0 {
		methods = append(methods, "APIKEY")
	}
	tags, _ := ident["tags"].([]any)
	schema, _ := d["subscription_schema"].([]any)
	raw, _ := d["events"].([]any)
	events := make([]object, 0, len(raw))
	for _, row := range raw {
		e, _ := row.(object)
		id, _ := e["identity"].(object)
		events = append(events, object{"identity": id, "name": id["name"], "description": e["description"], "parameters": e["parameters"], "output_schema": e["output_schema"]})
	}
	return object{
		"name": p.ID.String(), "author": ident["author"], "description": ident["description"], "label": ident["label"],
		"icon": a.icon(tenant, ident["icon"]), "icon_dark": a.icon(tenant, ident["icon_dark"]),
		"tags": append([]any{}, tags...), "plugin_id": p.ID.Plugin, "plugin_unique_identifier": p.Identifier,
		"subscription_constructor": ctor, "subscription_schema": append([]any{}, schema...),
		"supported_creation_methods": methods, "events": events,
	}
}

func (a API) triggers(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if path := r.PathValue("trigger"); path != "" {
		if raw, key, ok := strings.Cut(path, "/subscriptions/builder/"); ok {
			return a.readTriggerDraft(w, r, sc, raw, key)
		}
		if raw, ok := strings.CutSuffix(path, "/subscriptions/list"); ok {
			if _, err := a.Service.AuthorizeTriggerEditor(r.Context(), "plugin_preferences"); err != nil {
				return err
			}
			id, err := domain.ParseID(raw)
			if err != nil {
				return err
			}
			rows, err := a.Service.ListTriggerSubscriptions(r.Context(), sc, id)
			return pluginReply(w, "", rows, err)
		}
		end := strings.LastIndexByte(path, '/')
		if end < 1 {
			return domain.ErrMissing
		}
		provider, op := path[:end], path[end+1:]
		if op != "info" && op != "icon" {
			return domain.ErrMissing
		}
		id, err := domain.ParseID(provider)
		if err != nil {
			return err
		}
		p, err := a.Service.Daemon.TriggerProvider(r.Context(), sc.Tenant, id)
		if err != nil {
			return err
		}
		if op == "icon" {
			identity, _ := p.Declaration["identity"].(object)
			name, ok := identity["icon"].(string)
			if !ok {
				name = "None"
			}
			return pluginReply(w, "", a.icon(sc.Tenant, name), nil)
		}
		return pluginReply(w, "", a.triggerView(sc.Tenant, p), nil)
	}
	list, err := a.Service.Daemon.TriggerProviders(r.Context(), sc.Tenant)
	if err != nil {
		return err
	}
	out := make([]object, 0, len(list))
	for _, p := range list {
		out = append(out, a.triggerView(sc.Tenant, p))
	}
	return pluginReply(w, "", out, nil)
}
