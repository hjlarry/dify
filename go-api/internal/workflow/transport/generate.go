package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func (a API) editorRoutes(mux *http.ServeMux) {
	a.console(mux, "POST", "/workflow-fragment", "app_edit", a.generateFragment)
	mux.HandleFunc("POST /console/api/workflow-generate", a.Required(a.generateWorkflow))
	mux.HandleFunc("POST /console/api/workflow-generate/stream", a.Required(a.generateWorkflow))
	mux.HandleFunc("POST /console/api/workflow-generate/suggestions", a.Required(a.workflowSuggestions))
	mux.HandleFunc("POST /console/api/instruction-generate/template", a.Required(instructionTemplate))
	for _, route := range []string{"instruction-generate", "rule-generate", "rule-code-generate", "rule-structured-output-generate"} {
		mux.HandleFunc("POST /console/api/"+route, a.Required(func(w http.ResponseWriter, r *http.Request) { a.generate(w, r, route) }))
	}
}

func instructionTemplate(w http.ResponseWriter, r *http.Request) {
	var body provider.Object
	if !httpserver.DecodeJSON(w, r, &body, 1<<20) {
		return
	}
	if _, ok := body["type"]; !ok {
		httpserver.MissingFields(w, "type")
		return
	}
	key, ok := body["type"].(string)
	if !ok {
		invalidGeneration(w)
		return
	}
	var data string
	switch key {
	case "prompt":
		data = generation.InstructionTemplate
	case "code":
		data = generation.CodeTemplate
	default:
		httpserver.WriteError(w, 400, "invalid_param", "Invalid type: "+key)
		return
	}
	httpserver.WriteJSON(w, 200, provider.Object{"data": data})
}

func invalidGeneration(w http.ResponseWriter) {
	httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid generation parameters.")
}

func editorInput(w http.ResponseWriter, body provider.Object) (workflow.EditorModel, bool) {
	var cfg workflow.EditorModel
	model, ok := body["model_config"].(provider.Object)
	if !ok {
		invalidGeneration(w)
		return cfg, false
	}
	providerName, p := model["provider"].(string)
	name, n := model["name"].(string)
	mode, _ := model["mode"].(string)
	params := provider.Object{}
	if v, exists := model["completion_params"]; exists {
		params, ok = v.(provider.Object)
	}
	if !p || !n || !ok || mode != "completion" && mode != "chat" {
		invalidGeneration(w)
		return cfg, false
	}
	return workflow.EditorModel{Provider: providerName, Name: name, Mode: mode, Parameters: params}, true
}

func (a API) generate(w http.ResponseWriter, r *http.Request, route string) {
	ctx := r.Context()
	user, ok := identity.Console(ctx)
	if !ok {
		reject(w, identity.ErrSession)
		return
	}
	sc := provider.Scope{Tenant: user.ID, Account: user.AccountID}
	var body provider.Object
	if !httpserver.DecodeJSON(w, r, &body, 16<<20) {
		return
	}
	var missing []string
	fields := []string{"instruction", "model_config"}
	if route == "instruction-generate" {
		fields = append([]string{"flow_id"}, fields...)
	}
	for _, key := range fields {
		if _, ok := body[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return
	}
	task, ok := body["instruction"].(string)
	if !ok {
		invalidGeneration(w)
		return
	}
	cfg, ok := editorInput(w, body)
	if !ok {
		return
	}
	var out provider.Object
	var err error
	var flag bool
	if v, exists := body["no_variable"]; exists && (route == "rule-generate" || route == "rule-code-generate") {
		flag, ok = httpserver.InputBool(v)
		if !ok {
			invalidGeneration(w)
			return
		}
	}
	switch route {
	case "instruction-generate":
		a.instruction(w, r, cfg, task, body)
		return
	case "rule-generate":
		out, err = a.Service.GenerateRule(ctx, sc, cfg, "", task, flag)
	case "rule-code-generate":
		lang := "javascript"
		if v, exists := body["code_language"]; exists {
			lang, ok = v.(string)
			if !ok {
				invalidGeneration(w)
				return
			}
		}
		out, err = a.Service.GenerateCode(ctx, sc, cfg, "", task, lang)
	case "rule-structured-output-generate":
		out, err = a.Service.GenerateSchema(ctx, sc, cfg, task)
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, out)
}

func (a API) instruction(w http.ResponseWriter, r *http.Request, cfg workflow.EditorModel, task string, body provider.Object) {
	ctx := r.Context()
	flow, _ := body["flow_id"].(string)
	language := "javascript"
	for _, k := range []string{"flow_id", "current", "node_id", "language", "ideal_output"} {
		if raw, present := body[k]; present {
			if _, ok := raw.(string); !ok {
				invalidGeneration(w)
				return
			}
		}
	}
	if v, ok := body["language"].(string); ok {
		language = v
	}
	node, _ := body["node_id"].(string)
	current, _ := body["current"].(string)
	ideal, _ := body["ideal_output"].(string)
	scene := "app_view_layout"
	if node == "" {
		scene = "app_log_and_annotation"
	}
	// These requests can copy a draft run or a conversation into a model
	// prompt. Apply the same scope as the corresponding history reader.
	sc, err := a.Apps.Authorize(ctx, flow, scene, false)
	if err != nil {
		reject(w, err)
		return
	}
	p := domain.Principal{Tenant: sc.Tenant, App: flow, User: sc.Account, Role: "account"}
	out, err := a.Service.GenerateInstruction(ctx, p, cfg, node, language, generation.Revision{Current: current, Instruction: task, IdealOutput: ideal})
	var failure workflow.InstructionError
	if errors.As(err, &failure) {
		httpserver.WriteJSON(w, 400, provider.Object{"error": failure.Error()})
		return
	}

	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, out)
}

func (a API) workflowSuggestions(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.Console(r.Context())
	if !ok {
		reject(w, identity.ErrSession)
		return
	}
	var body provider.Object
	if !httpserver.DecodeJSON(w, r, &body, 1<<20) {
		return
	}
	if _, exists := body["mode"]; !exists {
		httpserver.MissingFields(w, "mode")
		return
	}
	mode, _ := body["mode"].(string)
	lang, ok := body["language"].(string)
	if mode != "workflow" && mode != "advanced-chat" || body["language"] != nil && !ok {
		invalidGeneration(w)
		return
	}
	count := 4
	if raw, exists := body["count"]; exists {
		count = 0
		switch v := raw.(type) {
		case json.Number:
			if n, err := v.Float64(); err == nil && n == float64(int(n)) {
				count = int(n)
			}
		case string:
			count, _ = httpserver.OpenInteger(v)
		case bool:
			if v {
				count = 1
			}
		}
		if count < 1 || count > 6 {
			invalidGeneration(w)
			return
		}
	}
	sc := provider.Scope{Tenant: user.ID, Account: user.AccountID}
	list := a.Service.WorkflowSuggestions(r.Context(), sc, mode, lang, count)
	httpserver.WriteJSON(w, 200, provider.Object{"suggestions": list})
}
