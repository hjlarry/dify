package transport

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) registerAPITools(mux *http.ServeMux) {
	for _, op := range []string{"add", "update", "delete", "get", "tools", "schema", "remote", "test/pre"} {
		method, scene := "POST", "tool_manage"
		switch op {
		case "get", "tools", "remote":
			method, scene = "GET", ""
		case "schema", "test/pre":
			scene = ""
		}
		a.handle(mux, method, "tool-provider/api/"+op, scene, a.customAPI(op, false))
	}
}

func operationNames(rows []object, key string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		name, _ := row[key].(string)
		out = append(out, cmp.Or(name, "default_tool"))
	}
	return out
}

func (a API) openAPIList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true)
	if !ok {
		return nil
	}
	providers, err := a.Service.StoredTools(r.Context(), sc, "api", false)
	if err != nil {
		return err
	}
	start, end := page.Bounds(len(providers))
	rows := make([]object, 0, end-start)
	for _, p := range providers[start:end] {
		rows = append(rows, object{"name": p["name"], "icon": p["icon"], "description": localized(p["description"], "en_US"),
			"labels": p["labels"], "tools": operationNames(domain.ToolObjects(p["tools"]), "name")})
	}
	page.Write(w, "get.api_tool_provider", object{"workspace_id": sc.Tenant}, len(providers), rows)
	return nil
}

func apiDocument(b *httpserver.OpenBody) string {
	schema := toolString(b, "schema")
	switch toolString(b, "schema_type") {
	case "openapi", "swagger", "openai_plugin", "openai_actions":
	default:
		b.Reject("schema_type", "enum", "Input should be 'openapi', 'swagger', 'openai_plugin' or 'openai_actions'")
	}
	return schema
}

func (a API) saveAPI(w http.ResponseWriter, r *http.Request, sc domain.Scope, op string, open bool) (string, error) {
	b, ok := httpserver.ReadOpenBody(w, r, "ApiToolProviderPayload", bodyLimit)
	if !ok {
		return "", nil
	}
	var row domain.StoredProvider
	original := ""
	field := "provider"
	if open {
		field = "name"
		original = r.PathValue("provider_name")
	} else if op == "update" {
		original = toolString(b, "original_provider")
	}
	row.Name = strings.TrimSpace(toolString(b, field))
	row.Icon = emojiIcon(b, open)
	credentials := credentialValues(b)
	row.API.Schema = apiDocument(b)
	row.API.Privacy = b.String("privacy_policy", false, 0)
	if text := b.String("custom_disclaimer", false, 0); text != nil {
		row.API.Disclaimer = *text
	}
	row.Labels = toolLabels(b)
	if open && !b.Valid(w) || !open && !b.ValidFields(w) {
		return "", nil
	}
	if op == "update" && original == "" {
		return "", domain.ErrInvalid
	}
	err := a.Service.SaveAPI(r.Context(), sc, row, original, credentials, r.Header.Get("X-Request-Env"))
	return row.Name, err
}

func (a API) customAPI(op string, open bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		env := r.Header.Get("X-Request-Env")
		name := r.PathValue("provider_name")
		if !open {
			name = r.URL.Query().Get("provider")
		}
		status := http.StatusOK
		switch op {
		case "test/pre":
			b, ok := httpserver.ReadOpenBody(w, r, "ApiToolTestPayload", bodyLimit)
			if !ok {
				return nil
			}
			provider := b.String("provider_name", false, 0)
			if provider != nil {
				name = *provider
			}
			credentials := credentialValues(b)
			tool := toolString(b, "tool_name")
			raw := apiDocument(b)
			values, present := b.Take("parameters", true)
			params, ok := values.(object)
			if present && !ok {
				b.Reject("parameters", "dict_type", "Input should be a valid dictionary")
			}
			if !b.ValidFields(w) {
				return nil
			}
			out, err := a.Service.TestAPI(ctx, sc, name, tool, raw, env, credentials, params)
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, status, out)
			return nil
		case "remote":
			target := r.URL.Query().Get("url")
			u, err := url.Parse(target)
			if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
				return domain.ErrInvalid
			}
			response, err := a.Service.RemoteAPI(ctx, target, env)
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, status, response)
			return nil
		case "schema":
			var body struct {
				Schema string `json:"schema"`
			}
			if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
				return nil
			}
			result, err := a.Service.ParseAPI(ctx, body.Schema, env)
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, status, result)
			return nil
		case "delete":
			if !open {
				var body struct {
					Provider string `json:"provider"`
				}
				if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
					return nil
				}
				name = body.Provider
			}
			if err := a.Service.Store.RemoveAPI(ctx, sc, name); err != nil {
				return apiToolError(w, open, name, err)
			}
			httpserver.WriteJSON(w, status, object{"result": "success"})
			return nil
		case "add", "update":
			saved, err := a.saveAPI(w, r, sc, op, open)
			if err != nil {
				return apiToolError(w, open, name, err)
			}
			if saved == "" {
				return nil
			}
			if !open {
				httpserver.WriteJSON(w, status, object{"result": "success"})
				return nil
			}
			name = saved
			if op == "add" {
				status = http.StatusCreated
			}
		}
		result, err := a.Service.CustomAPI(ctx, sc, name, op == "tools")
		if err != nil {
			return apiToolError(w, open, name, err)
		}
		if op == "tools" {
			httpserver.WriteJSON(w, status, result["tools"])
			return nil
		}
		if open {
			result["name"] = name
			result["tools"] = operationNames(domain.ToolObjects(result["tools"]), "operation_id")
		}
		httpserver.WriteJSON(w, status, result)
		return nil
	}
}

func apiToolError(w http.ResponseWriter, open bool, name string, err error) error {
	if open && errors.Is(err, domain.ErrMissing) {
		httpserver.WriteJSON(w, 404, object{"status": 404, "code": "provider_not_found", "message": "you have not added provider " + name,
			"hint": "Provider ids look like langgenius/openai/openai; get.plugin shows them under provides."})
		return nil
	}
	return err
}
