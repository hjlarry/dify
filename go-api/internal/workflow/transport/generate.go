package transport

import (
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func (a API) editorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /console/api/instruction-generate/template", a.Required(instructionTemplate))
	for _, route := range []string{"rule-generate", "rule-code-generate", "rule-structured-output-generate"} {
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
	return workflow.EditorModel{Provider: providerName, Name: name, Parameters: params}, true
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
	for _, key := range []string{"instruction", "model_config"} {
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
