package transport

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func graphPosition(raw any, keys ...string) (provider.Object, bool) {
	input, _ := raw.(provider.Object)
	output := provider.Object{}
	for _, key := range keys {
		var s string
		switch v := input[key].(type) {
		case string:
			s = strings.TrimSpace(v)
		case json.Number:
			s = v.String()
		default:
			return nil, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, false
		}
		output[key] = f
	}
	return output, true
}

// Studio owns additional node and edge wrapper metadata. Validate the
// required fields without discarding extra renderer or container fields.
func currentGraph(raw any) (*generation.Graph, bool) {
	if raw == nil {
		return nil, true
	}
	data, _ := raw.(provider.Object)
	vp, ok := graphPosition(data["viewport"], "x", "y", "zoom")
	if !ok {
		return nil, false
	}
	rows := func(name string, keys ...string) ([]provider.Object, bool) {
		input, ok := data[name].([]any)
		if !ok {
			return nil, false
		}
		result := make([]provider.Object, 0, len(input))
		for _, item := range input {
			row, _ := item.(provider.Object)
			for _, key := range keys {
				if _, ok := row[key].(string); !ok {
					return nil, false
				}
			}
			for key, value := range row {
				if value == nil {
					delete(row, key)
				}
			}
			result = append(result, row)
		}
		return result, true
	}
	nodes, ok := rows("nodes", "id", "type")
	if !ok {
		return nil, false
	}
	for _, node := range nodes {
		if _, ok := node["data"].(provider.Object); !ok {
			return nil, false
		}
		pos, ok := graphPosition(node["position"], "x", "y")
		if !ok {
			return nil, false
		}
		node["position"] = pos
	}
	edges, ok := rows("edges", "id", "source", "target", "type")
	if !ok {
		return nil, false
	}
	return &generation.Graph{Nodes: nodes, Edges: edges, Viewport: vp}, true
}

func workflowInput(w http.ResponseWriter, body provider.Object) (generation.Request, bool) {
	var missing []string
	for _, k := range []string{"mode", "instruction", "model_config"} {
		if _, ok := body[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return generation.Request{}, false
	}
	var req generation.Request
	mode, _ := body["mode"].(string)
	prompt, valid := body["instruction"].(string)
	sample, ok := body["ideal_output"].(string)
	_, given := body["ideal_output"]
	graph, shape := currentGraph(body["current_graph"])
	if mode != "workflow" && mode != "advanced-chat" && mode != "auto" || !valid || given && !ok || !shape {
		invalidGeneration(w)
		return req, false
	}
	return generation.Request{Mode: mode, Instruction: prompt, IdealOutput: sample, Current: graph}, true
}

func instructionGuard(w http.ResponseWriter, input generation.Request) bool {
	reject := func(message, code, detail string) bool {
		httpserver.WriteJSON(w, 400, provider.Object{"error": message, "errors": []provider.Object{{"code": code, "detail": detail}}})
		return false
	}
	if strings.TrimSpace(input.Instruction) == "" {
		return reject("Instruction is required", "EMPTY_INSTRUCTION", "Instruction is required")
	}
	if utf8.RuneCountInString(input.Instruction) > 10000 || utf8.RuneCountInString(input.IdealOutput) > 10000 {
		return reject("Instruction is too long", "INSTRUCTION_TOO_LONG", "Instruction and ideal output must each be at most 10000 characters")
	}
	return true
}

func (a API) generateWorkflow(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.Console(r.Context())
	if !ok {
		reject(w, identity.ErrSession)
		return
	}
	var body provider.Object
	if !httpserver.DecodeJSON(w, r, &body, 16<<20) {
		return
	}
	input, ok := workflowInput(w, body)
	if !ok {
		return
	}
	cfg, ok := editorInput(w, body)
	if !ok || !instructionGuard(w, input) {
		return
	}
	scope := provider.Scope{Tenant: user.ID, Account: user.AccountID}
	if !strings.HasSuffix(r.URL.Path, "/stream") {
		result, err := a.Service.GenerateWorkflow(r.Context(), scope, cfg, input, nil)
		if err != nil {
			reject(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, result)
		return
	}
	stream, err := sse.NewWriter(w)
	if err != nil {
		reject(w, err)
		return
	}
	var writeErr error
	result, err := a.Service.GenerateWorkflow(r.Context(), scope, cfg, input, func(plan provider.Object) error {
		writeErr = stream.WriteData(plan)
		return writeErr
	})
	if writeErr != nil || r.Context().Err() != nil {
		return
	}
	if err != nil {
		detail := "Model invocation failed"
		var failure *identity.Rejection
		if errors.As(err, &failure) {
			detail = failure.Message
		}
		result = generation.Failed("", generation.Issue{Code: "MODEL_ERROR", Detail: detail})
	}
	_ = stream.WriteData(struct {
		generation.Result
		Event string `json:"event"`
	}{result, "result"})
}
