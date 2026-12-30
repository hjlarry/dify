package transport

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

//go:embed schema_definitions.json
var schemaDefinitions json.RawMessage

func (a API) defaults(mux *http.ServeMux, path string) {
	nodes := domain.WorkflowDefaults(config.HTTPRequestNode())
	order := []string{"llm", "parameter-extractor", "question-classifier", "code", "http-request", "trigger-schedule", "trigger-plugin", "iteration", "template-transform", "trigger-webhook"}
	all := make([]map[string]any, 0, len(order))
	for _, key := range order {
		all = append(all, nodes[key])
	}
	js := map[string]any{}
	for k, v := range nodes["code"]["config"].(map[string]any) {
		js[k] = v
	}
	js["code_language"] = "javascript"
	js["code"] = "\nfunction main({arg1, arg2}) {\n    return {\n        result: arg1 + arg2\n    }\n}\n"
	endpoint := path + "/default-workflow-block-configs"
	get := func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		app, err := a.Service.Detail(r.Context(), s)
		if err != nil {
			return err
		}
		if app["mode"] != "workflow" && app["mode"] != "advanced-chat" {
			return domain.ErrMissing
		}
		key := r.PathValue("block")
		if key == "" {
			httpserver.WriteJSON(w, 200, all)
			return nil
		}
		var filters map[string]any
		if raw := r.URL.Query().Get("q"); raw != "" && json.Unmarshal([]byte(raw), &filters) != nil {
			return identity.Reject(400, "invalid_param", "Invalid filters")
		}
		result := nodes[key]
		if result == nil {
			result = map[string]any{}
		}
		if key == "code" {
			if v, ok := filters["code_language"]; ok {
				switch v {
				case "javascript":
					result = map[string]any{"type": "code", "config": js}
				case "python3":
				default:
					return identity.Reject(400, "invalid_param", "Unsupported code language")
				}
			}
		}
		httpserver.WriteJSON(w, http.StatusOK, result)
		return nil
	}
	for _, route := range []string{endpoint, endpoint + "/{block}"} {
		a.handle(mux, "GET", route, "app_view_layout", false, get)
	}
	mux.HandleFunc("GET "+prefix+"/spec/schema-definitions", a.Required(func(w http.ResponseWriter, r *http.Request) { httpserver.WriteJSON(w, 200, schemaDefinitions) }))
}

func openNodeTypes(w http.ResponseWriter, r *http.Request, _ identity.OpenCaller) {
	name := r.PathValue("node_type")
	types := domain.NodeTypes()
	if name == "" {
		httpserver.WriteJSON(w, 200, domain.View{"data": types})
		return
	}
	for _, node := range types {
		if node.Type != name {
			continue
		}
		defaults := domain.WorkflowDefaults(config.HTTPRequestNode())[name]
		if defaults == nil {
			defaults = map[string]any{}
		}
		if cfg, ok := defaults["config"].(map[string]any); ok {
			domain.CompleteNodeConfig(name, cfg)
		}
		httpserver.WriteJSON(w, 200, domain.View{"type": name, "version": node.Version, "schema": node.Schema(), "default_config": defaults})
		return
	}
	httpserver.WriteJSON(w, 404, domain.View{"status": 404, "code": "node_type_not_found", "message": "No node type with this name exists on this server.", "hint": "List the node types with get.node_type."})
}
