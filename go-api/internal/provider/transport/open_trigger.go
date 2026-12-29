package transport

import (
	"cmp"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func openTriggerRow(view object, lang string) object {
	label, _ := localized(view["label"], lang).(string)
	description, _ := localized(view["description"], lang).(string)
	name, _ := view["name"].(string)
	return object{"provider": name, "label": cmp.Or(label, name), "description": description,
		"supported_creation_methods": view["supported_creation_methods"], "plugin_id": view["plugin_id"], "plugin_unique_identifier": view["plugin_unique_identifier"]}
}

func (a API) openTriggers(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, false)
	if !ok {
		return nil
	}
	list, err := a.Service.Daemon.TriggerProviders(r.Context(), sc.Tenant)
	if err != nil {
		return err
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	start, end := page.Bounds(len(list))
	rows := make([]object, 0, end-start)
	for _, p := range list[start:end] {
		v := a.triggerView(sc.Tenant, p)
		row := openTriggerRow(v, lang)
		row["event_count"] = len(v["events"].([]object))
		rows = append(rows, row)
	}
	page.Write(w, "get.trigger_provider", object{"workspace_id": sc.Tenant}, len(list), rows)
	return nil
}

func triggerFields(raw any, lang string, parameter bool) []object {
	fields, _ := raw.([]any)
	schema := make([]any, 0, len(fields))
	for _, v := range fields {
		f, ok := v.(object)
		if !ok {
			continue
		}
		field := maps.Clone(f)
		delete(field, "show_on")
		if parameter {
			field["placeholder"] = field["description"]
		}
		schema = append(schema, field)
	}
	return credentialFields(schema, lang)
}

func (a API) openTriggerDetail(w http.ResponseWriter, r *http.Request, sc domain.Scope, p domain.TriggerProvider, allowed bool) error {
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	v := a.triggerView(sc.Tenant, p)
	row := openTriggerRow(v, lang)
	events := []object{}
	for _, event := range v["events"].([]object) {
		identity, _ := event["identity"].(object)
		name, _ := event["name"].(string)
		label, _ := localized(identity["label"], lang).(string)
		description, _ := localized(event["description"], lang).(string)
		events = append(events, object{"name": name, "label": cmp.Or(label, name), "description": description})
	}
	ctor, _ := v["subscription_constructor"].(object)
	props := triggerFields(v["subscription_schema"], lang, false)
	creds := triggerFields(ctor["credentials_schema"], lang, false)
	params := triggerFields(ctor["parameters"], lang, true)
	row["events"], row["subscription_form"], row["credential_form"], row["parameter_form"] = events, props, creds, params
	subs, hints := []object{}, []object{}
	if allowed {
		subs, err = a.Service.VisibleSubscriptions(r.Context(), sc, p)
		if err != nil {
			return err
		}
		base := object{"workspace_id": sc.Tenant, "provider": r.PathValue("provider"), "name": nil}
		methods := v["supported_creation_methods"].([]string)
		if slices.Contains(methods, "MANUAL") {
			input := maps.Clone(base)
			input["properties"] = nil
			hints = append(hints, object{"op": "create.trigger_provider.subscription", "summary": "Create a manual subscription: fill properties from form", "input": input, "form": props})
		}
		if slices.Contains(methods, "APIKEY") {
			input := maps.Clone(base)
			input["credentials"] = nil
			summary := "Create an API-key subscription: fill credentials from form"
			if len(params) > 0 {
				input["parameters"] = nil
				summary += " and parameters from parameter_form"
			}
			hints = append(hints, object{"op": "create.trigger_provider.api_key_subscription", "summary": summary, "input": input, "form": creds})
		}
	}
	row["subscriptions"], row["hints"] = subs, hints
	httpserver.WriteJSON(w, 200, row)
	return nil
}

func (a API) openTrigger(resource string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		detail := resource == "provider"
		var accessErr error
		if r.Method == http.MethodDelete {
			_, accessErr = a.Service.Authorize(r.Context(), "plugin_preferences")
		} else {
			_, accessErr = a.Service.AuthorizeTriggerEditor(r.Context(), "plugin_preferences")
			if accessErr == nil && resource == "api-key" {
				_, accessErr = a.Service.AuthorizeTriggerEditor(r.Context(), "credential_manage")
			}
		}
		if accessErr != nil && (!detail || !errors.Is(accessErr, domain.ErrForbidden)) {
			return accessErr
		}
		name := r.PathValue("provider")
		id, err := domain.ParseID(name)
		var p domain.TriggerProvider
		if err == nil {
			p, err = a.Service.Daemon.TriggerProvider(r.Context(), sc.Tenant, id)
		} else {
			err = domain.ErrMissing
		}
		if errors.Is(err, domain.ErrMissing) {
			httpserver.WriteJSON(w, 404, object{"code": "provider_not_found", "status": 404, "message": "No trigger provider with this id in the workspace.", "hint": "Trigger provider ids look like langgenius/lark_trigger/lark_trigger; get.trigger_provider lists them."})
			return nil
		}
		if err != nil {
			return err
		}
		if detail {
			return a.openTriggerDetail(w, r, sc, p, accessErr == nil)
		}
		if r.Method != http.MethodGet {
			return a.writeSubscription(w, r, sc, p, resource == "api-key")
		}
		list, err := a.Service.VisibleSubscriptions(r.Context(), sc, p)
		if err != nil {
			return err
		}
		key := r.PathValue("subscription_id")
		if key != "" {
			return openSubscription(w, list, key, 200)
		}
		page, ok := httpserver.ParseOpenPage(w, r, 20, false)
		if !ok {
			return nil
		}
		start, end := page.Bounds(len(list))
		page.Write(w, "get.trigger_provider.subscription", object{"workspace_id": sc.Tenant, "provider": name}, len(list), list[start:end])
		return nil
	}
}

func openSubscription(w http.ResponseWriter, rows []object, key string, status int) error {
	for _, row := range rows {
		if row["id"] == key {
			httpserver.WriteJSON(w, status, row)
			return nil
		}
	}
	return missingSubscription(w)
}
func missingSubscription(w http.ResponseWriter) error {
	httpserver.WriteJSON(w, 404, object{"status": 404, "code": "trigger_subscription_not_found", "message": "No trigger subscription with this id for this provider in this workspace.", "hint": "Trigger subscriptions are listed under get.trigger_provider.subscription."})
	return nil
}
