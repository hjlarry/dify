package usecase

import (
	"cmp"
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"slices"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Object = domain.Object

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func names(list []domain.Credential) []domain.Credential {
	if list == nil {
		return []domain.Credential{}
	}
	return list
}

func (w Workspace) Simple(p domain.Provider) Object {
	d := p.Declaration
	info := Object{"provider": p.ID.String(), "tenant_id": w.Scope.Tenant, "label": d["label"], "supported_model_types": d["supported_model_types"]}
	for _, key := range []string{"icon_small", "icon_small_dark"} {
		info[key] = nil
		if d[key] != nil {
			path := w.ConsoleURL + "/console/api/workspaces/" + w.Scope.Tenant + "/model-providers/" + p.ID.String() + "/" + key + "/"
			info[key] = Object{"en_US": path + "en_US", "zh_Hans": path + "zh_Hans"}
		}
	}
	return info
}

func (w Workspace) CustomTargets(id domain.ID) []domain.Target {
	keys := []domain.Target{}
	seen := map[domain.Target]bool{}
	for key := range w.Config.Custom {
		if key.Provider == id && key.Model != "" {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	for key := range w.Config.Saved {
		if key.Provider == id && key.Model != "" && !seen[key] {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b domain.Target) int {
		if a.Type != b.Type {
			return cmp.Compare(a.Type, b.Type)
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return keys
}

func (w Workspace) List(typ string, summary bool) []Object {
	result := []Object{}
	for _, p := range w.Providers {
		if !p.Supports(typ) {
			continue
		}
		item := w.Simple(p)
		for _, k := range []string{"description", "configurate_methods"} {
			item[k] = p.Declaration[k]
		}
		base := domain.Target{Provider: p.ID}
		current, ready := w.Config.Active(base)
		customModels, unadded := []Object{}, []Object{}
		hasCustom := false
		for _, key := range w.CustomTargets(p.ID) {
			if _, added := w.Config.Custom[key]; !added {
				unadded = append(unadded, Object{"model": key.Model, "model_type": key.Type})
				continue
			}
			keyCred, usable := w.Config.Active(key)
			hasCustom = hasCustom || usable
			customModels = append(customModels, Object{"model": key.Model, "model_type": key.Type, "credentials": nil, "current_credential_id": nullable(keyCred.ID),
				"current_credential_name": nullable(keyCred.Name), "available_model_credentials": names(w.Config.Saved[key]), "unadded_to_model_list": false})
		}
		status := "no-configure"
		if hasCustom || ready {
			status = "active"
		}
		custom := Object{"status": status, "current_credential_id": nullable(current.ID), "current_credential_name": nullable(current.Name), "available_credentials": names(w.Config.Saved[base])}
		system := Object{"enabled": len(w.Config.System[p.ID]) > 0}
		active, hosted := w.hosted(p.ID)
		pref := w.Config.Preferred[p.ID]
		if pref == "" {
			pref = "custom"
			if hosted && !ready && !hasCustom {
				pref = "system"
			}
		}
		item["preferred_provider_type"] = pref
		if summary {
			delete(item, "tenant_id")
			item["plugin_id"] = p.ID.Plugin
			item["is_configured"] = ready || hasCustom || hosted
			custom["has_custom_models"], custom["current_credential_usable"] = len(customModels) > 0, ready
		} else {
			for _, k := range []string{"background", "help", "provider_credential_schema", "model_credential_schema"} {
				item[k] = p.Declaration[k]
			}
			custom["custom_models"], custom["can_added_models"] = customModels, unadded
			configs := []Object{}
			for _, q := range w.Config.System[p.ID] {
				configs = append(configs, Object{"quota_type": q.Name, "quota_unit": q.Unit, "quota_limit": q.Limit, "quota_used": q.Used, "is_valid": q.Valid, "restrict_models": restricted(q)})
			}
			system["current_quota_type"], system["quota_configurations"] = nullable(active.Name), configs
		}
		item["custom_configuration"], item["system_configuration"] = custom, system
		result = append(result, item)
	}
	return result
}

func (w Workspace) hasModel(p domain.Provider, t domain.Target) bool {
	if b, ok := w.Config.Custom[t]; ok && b.Valid {
		return true
	}
	for _, m := range p.Models() {
		if m["model_type"] == t.Type && m["model"] == t.Model {
			return true
		}
	}
	return false
}

func (w Workspace) Default(typ string) (domain.Target, bool) {
	t, ok := w.Config.Defaults[typ]
	if ok {
		return t, true
	}
	for _, p := range w.Providers {
		for _, m := range p.Models() {
			name, _ := m["model"].(string)
			key := domain.Target{Provider: p.ID, Model: name, Type: typ}
			if m["model_type"] == typ && m["deprecated"] != true {
				if _, err := w.pick(key); err == nil {
					return key, true
				}
			}
		}
		for _, key := range w.CustomTargets(p.ID) {
			if key.Type == typ {
				if _, ok := w.Config.Active(key); ok && w.Config.IsEnabled(key) {
					return key, true
				}
			}
		}
	}
	return domain.Target{}, false
}

func (w Workspace) DefaultView(typ string) Object {
	t, ok := w.Config.Defaults[typ]
	if !ok {
		return nil
	}
	p, err := domain.Find(w.Providers, t.Provider)
	if err != nil {
		p = domain.Provider{ID: t.Provider, Declaration: Object{"label": Object{"en_US": t.Provider.Name, "zh_Hans": t.Provider.Name}, "supported_model_types": []string{typ}}}
	}
	return Object{"provider": w.Simple(p), "model": t.Model, "model_type": t.Type}
}

func (w Workspace) modelStatus(key domain.Target) string {
	status := "no-configure"
	if _, err := w.pick(key); err == nil {
		status = "active"
	} else if errors.Is(err, commercial.ErrQuotaExceeded) {
		status = "quota-exceeded"
	}
	if b, exists := w.Config.Custom[key]; exists && b.CredentialID == "" {
		status = "credential-removed"
	}
	if !w.Config.IsEnabled(key) {
		status = "disabled"
	}

	return status
}

// ModelStates reports the selected models, including disabled or deprecated
// entries omitted from AvailableModels. Only requested custom schemas are read.
func (s *Service) ModelStates(ctx context.Context, scope domain.Scope, targets []domain.Target) (map[domain.Target]string, error) {
	out := make(map[domain.Target]string, len(targets))
	if len(targets) == 0 {
		return out, nil
	}
	w, err := s.Workspace(ctx, scope)
	if err != nil {
		return nil, err
	}
	for _, t := range targets {
		if _, seen := out[t]; seen {
			continue
		}
		out[t] = "not_found"
		p, err := w.Provider(t)
		if err != nil {
			continue
		}
		var schema Object
		for _, m := range p.Models() {
			if m["model_type"] == t.Type && m["model"] == t.Model {
				schema = m
				break
			}
		}
		if schema == nil {
			if _, ok := w.Config.Custom[t]; !ok {
				continue
			}
			schema, err = s.customSchema(ctx, w, t)
			if err != nil {
				return nil, err
			}
		}
		status := w.modelStatus(t)
		if status == "active" && schema["deprecated"] == true {
			status = "deprecated"
		}
		out[t] = status
	}
	return out, nil
}

func (s *Service) Models(ctx context.Context, w Workspace, p domain.Provider, typ string) ([]Object, error) {
	return s.models(ctx, w, p, typ, false)
}
func (s *Service) models(ctx context.Context, w Workspace, p domain.Provider, typ string, includeDeprecated bool) ([]Object, error) {
	result := []Object{}
	simple := w.Simple(p)
	add := func(key domain.Target, m Object, source string) {
		if typ != "" && (key.Type != typ || !includeDeprecated && m["deprecated"] == true) {
			return
		}
		status := w.modelStatus(key)
		if typ != "" && status != "active" {
			return
		}
		item := Object{"model": key.Model, "model_type": key.Type, "fetch_from": source, "status": status, "label": m["label"], "features": m["features"], "model_properties": m["model_properties"], "deprecated": m["deprecated"] == true}
		if item["model_properties"] == nil {
			item["model_properties"] = Object{}
		}
		if item["label"] == nil {
			item["label"] = Object{"en_US": key.Model, "zh_Hans": key.Model}
		}
		if typ == "" {
			item["provider"] = simple
		}
		result = append(result, item)
	}
	for _, m := range p.Models() {
		name, _ := m["model"].(string)
		kind, _ := m["model_type"].(string)
		key := domain.Target{Provider: p.ID, Model: name, Type: kind}
		if key.Valid() && name != "" {
			add(key, m, "predefined-model")
		}
	}
	for _, t := range w.CustomTargets(p.ID) {
		if typ != "" && t.Type != typ {
			continue
		}
		if _, exists := w.Config.Custom[t]; !exists {
			continue
		}
		m, err := s.customSchema(ctx, w, t)
		if err != nil {
			return nil, err
		}
		add(t, m, "customizable-model")
	}
	return result, nil
}

func (s *Service) customSchema(ctx context.Context, w Workspace, t domain.Target) (Object, error) {
	if _, ok := w.Config.Active(t); !ok || !w.Config.IsEnabled(t) {
		return nil, nil
	}
	model, err := s.resolve(ctx, w, t, runtimePolicy)
	if err != nil {
		return nil, err
	}
	return s.Daemon.Schema(ctx, model)
}

// LLMMode checks the model catalog used by the editor. Predefined models
// can be configured before the user adds credentials. A custom model only
// needs the schema of the selected model, never unrelated providers.
func (s *Service) LLMMode(ctx context.Context, sc domain.Scope, t domain.Target) (string, error) {
	if t.Type != "llm" || !t.Valid() {
		return "", domain.ErrInvalid
	}
	w, err := s.workspace(ctx, sc, t)
	if err != nil {
		return "", err
	}
	p, err := w.Provider(t)
	if err != nil {
		return "", err
	}
	var schema Object
	for _, item := range p.Models() {
		if item["model_type"] == t.Type && item["model"] == t.Model && item["deprecated"] != true {
			schema = item
			break
		}
	}
	if schema == nil {
		if _, ok := w.Config.Custom[t]; !ok {
			return "", domain.ErrMissing
		}
		schema, err = s.customSchema(ctx, w, t)
		if err != nil {
			return "", err
		}
		if schema["deprecated"] == true {
			return "", domain.ErrMissing
		}
	}
	props, _ := schema["model_properties"].(Object)
	mode, _ := props["mode"].(string)
	return cmp.Or(mode, "completion"), nil
}

func (s *Service) AvailableModels(ctx context.Context, scope domain.Scope, typ string) ([]Object, error) {
	if !domain.ValidType(typ) {
		return nil, domain.ErrInvalid
	}
	ws, err := s.Workspace(ctx, scope)
	if err != nil {
		return nil, err
	}
	rows := []Object{}
	for _, p := range ws.Providers {
		if !p.Supports(typ) {
			continue
		}
		models, err := s.Models(ctx, ws, p, typ)
		if err != nil {
			return nil, err
		}
		if len(models) == 0 {
			continue
		}
		v := ws.Simple(p)
		delete(v, "supported_model_types")
		v["status"], v["models"] = "active", models
		rows = append(rows, v)
	}
	return rows, nil
}
