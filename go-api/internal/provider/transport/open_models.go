package transport

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/text/cases"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) language(r *http.Request, sc domain.Scope) (string, error) {
	profile, err := a.Service.Auth.Accounts.Profile(r.Context(), sc.Account)
	if err != nil {
		return "", err
	}
	if profile.Language == nil {
		return "en_US", nil
	}
	return strings.ReplaceAll(*profile.Language, "-", "_"), nil
}

func localized(raw any, language string) any {
	labels, _ := raw.(object)
	for _, key := range []string{language, "en_US"} {
		text, _ := labels[key].(string)
		if typed, ok := raw.(map[string]string); ok {
			text = typed[key]
		}
		if text != "" {
			return text
		}
	}
	return nil
}

func matches(query string, fields ...any) bool {
	if query == "" {
		return true
	}
	fold := cases.Fold()
	needle := fold.String(query)
	for _, field := range fields {
		if s, ok := field.(string); ok && strings.Contains(fold.String(s), needle) {
			return true
		}
	}
	return false
}

func modelRow(provider string, label any, m object, lang string) object {
	row := object{"provider": provider, "provider_label": label, "model": m["model"], "model_type": m["model_type"],
		"status": m["status"], "features": m["features"], "label": localized(m["label"], lang), "node_model": nil}
	if row["features"] == nil {
		row["features"] = []string{}
	}
	props, _ := m["model_properties"].(object)
	if mode, ok := props["mode"].(string); ok && mode != "" && m["model_type"] == "llm" {
		row["node_model"] = object{"provider": provider, "name": m["model"], "mode": mode, "completion_params": object{}}
	}
	return row
}

const modelTypeMessage = "Input should be 'llm', 'text-embedding', 'rerank', 'speech2text', 'moderation' or 'tts'"

func (a API) openModels(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true, "model_type", "provider", "query")
	if !ok {
		return nil
	}
	q := r.URL.Query()
	typ, provider, words := q.Get("model_type"), q.Get("provider"), q.Get("query")
	if q.Has("model_type") && !domain.ValidType(typ) {
		httpserver.ValidationFailed(w, httpserver.InvalidInput{Type: "enum", Loc: []any{"model_type"}, Message: modelTypeMessage})
		return nil
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	ws, err := a.Service.Workspace(r.Context(), sc)
	if err != nil {
		return err
	}
	rows := []object{}
	for _, p := range ws.Providers {
		id := p.ID.String()
		if provider != "" && id != provider {
			continue
		}
		models, err := a.Service.Models(r.Context(), ws, p, "")
		if err != nil {
			return err
		}
		label := localized(p.Declaration["label"], lang)
		for _, m := range models {
			if m["deprecated"] == true || typ != "" && m["model_type"] != typ {
				continue
			}
			row := modelRow(id, label, m, lang)
			if matches(words, row["model"], row["label"], id, label) {
				rows = append(rows, row)
			}
		}
	}
	start, end := page.Bounds(len(rows))
	unready := map[string]bool{}
	for _, row := range rows[start:end] {
		if row["status"] != "active" {
			unready[row["provider"].(string)] = true
		}
	}
	hints := []object{}
	for _, name := range slices.Sorted(maps.Keys(unready)) {
		hints = append(hints, object{"summary": "Set up this provider to use its models", "op": "describe.model_provider", "form": nil, "input": object{"workspace_id": sc.Tenant, "provider": name}})
	}
	httpserver.WriteJSON(w, 200, object{"page": page.Page, "limit": page.Limit, "data": rows[start:end], "total": len(rows), "has_more": end < len(rows), "hints": hints})
	return nil
}

// New clients only manage the enabled flag. A 1.21.1 caller may also send
// an empty disabled configuration, which must never enable a second selector.
func (a API) openSettings(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var body *httpserver.OpenBody
	if r.Method == http.MethodPut {
		var ok bool
		body, ok = httpserver.ReadOpenBody(w, r, "ModelSettingsPutPayload", bodyLimit)
		if !ok {
			return nil
		}
	} else {
		body = httpserver.OpenQuery(r)
	}
	var target domain.Target
	modelRef(body, &target)
	from, has := body.Take("config_from", true)
	if has && from != "predefined-model" && from != "custom-model" {
		body.Reject("config_from", "enum", "Input should be 'predefined-model' or 'custom-model'")
	}
	var enabled *bool
	if r.Method == http.MethodPut {
		enabled = body.Bool("enabled", true)
		if raw, sent := body.Take("load_balancing", false); sent {
			config, _ := raw.(object)
			entries, ok := config["entries"].([]any)
			if len(config) != 2 || config["enabled"] != false || !ok || len(entries) != 0 {
				body.Reject("load_balancing", "extra_forbidden", "Only the model's enabled flag can be changed")
			}
		}
	}
	if !body.Valid(w) {
		return nil
	}
	ws, p, err := a.modelWorkspace(r, sc)
	if err != nil {
		return err
	}
	target.Provider = p.ID
	active := ws.Config.IsEnabled(target)
	if enabled != nil {
		if err := a.Service.Store.SetEnabled(r.Context(), sc, target, *enabled); err != nil {
			return err
		}
		active = *enabled
	}
	httpserver.WriteJSON(w, 200, object{"model": target.Model, "model_type": target.Type, "config_from": from, "enabled": active})
	return nil
}
