package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) agentCallbacks(mux *http.ServeMux) {
	mux.HandleFunc("GET /inner/api/agent/sandbox-usage/state", httpserver.PluginInner(a.InnerKey, a.usageState))
	mux.HandleFunc("POST /inner/api/agent/sandbox-usage/events", httpserver.PluginInner(a.InnerKey, a.usageEvents))
	mux.HandleFunc("POST /inner/api/agent-call/temporary-skill-download", httpserver.PluginInner(a.InnerKey, a.temporarySkill))
	mux.HandleFunc("POST /inner/api/agent-call/child-runtime", httpserver.PluginInner(a.InnerKey, a.agentChild))
	mux.HandleFunc("POST /inner/api/agent-call/runtime", httpserver.PluginInner(a.InnerKey, a.agentCalls))
	mux.HandleFunc("POST /inner/api/agent/knowledge/investigations", httpserver.PluginInner(a.InnerKey, a.agentInvestigation))
	mux.HandleFunc("POST /inner/api/agent/knowledge/prepare", httpserver.PluginInner(a.InnerKey, a.agentSpace))
	mux.HandleFunc("GET /inner/api/agent-config/{agent}/skills/{name}/inspect", httpserver.PluginInner(a.InnerKey, a.agentConfig))
	mux.HandleFunc("PUT /inner/api/agent-config/{agent}/prompt", httpserver.PluginInner(a.InnerKey, a.agentEditPrompt))
	mux.HandleFunc("POST /inner/api/agent-config/{agent}/push", httpserver.PluginInner(a.InnerKey, a.agentPush))
	mux.HandleFunc("PATCH /inner/api/agent-config/{agent}/env", httpserver.PluginInner(a.InnerKey, a.agentEditEnv))
	mux.HandleFunc("PUT /inner/api/agent-config/{agent}/note", httpserver.PluginInner(a.InnerKey, a.agentEditNote))
	mux.HandleFunc("GET /inner/api/agent-config/{agent}/manifest", httpserver.PluginInner(a.InnerKey, a.agentConfig))
	mux.HandleFunc("GET /inner/api/agent-config/{agent}/prompt", httpserver.PluginInner(a.InnerKey, a.agentConfig))
	mux.HandleFunc("POST /inner/api/agent-config/{agent}/download-request", httpserver.PluginInner(a.InnerKey, a.agentConfigDownload))
	mux.HandleFunc("POST /inner/api/knowledge/retrieve", httpserver.PluginInner(a.InnerKey, a.agentKnowledge))
	mux.HandleFunc("POST /inner/api/agent/files/upload-request", httpserver.PluginInner(a.InnerKey, a.uploadRequest))
	mux.HandleFunc("POST /inner/api/agent/files/download-request", httpserver.PluginInner(a.InnerKey, a.downloadRequest))
	mux.HandleFunc("POST /files/upload/for-plugin", a.pluginUpload)
	mux.HandleFunc("POST /files/agent-call/upload", a.uploadCallFile)
	mux.HandleFunc("GET /files/agent-call/download", a.downloadCallFile)
	mux.HandleFunc("POST /inner/api/agent/tools/invoke", httpserver.PluginInner(a.InnerKey, a.agentTool))
	mux.HandleFunc("POST /inner/api/agent/llm/invoke", httpserver.PluginInner(a.InnerKey, a.agentModel))
}

func agentPayload(w http.ResponseWriter, r *http.Request, out any) bool {
	if !decodeAgent(w, r, out, 64<<20) {
		httpserver.WriteError(w, 400, "invalid_request", "Invalid request.")
		return false
	}
	return true
}

func agentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		httpserver.WriteError(w, 400, "invalid_request", "Invalid request.")
	case errors.Is(err, domain.ErrAgentApp):
		httpserver.WriteError(w, 404, "app_not_found", domain.ErrAgentApp.Error())
	case errors.Is(err, domain.ErrAgentTenant):
		httpserver.WriteError(w, 403, "app_tenant_mismatch", domain.ErrAgentTenant.Error())
	case errors.Is(err, run.ErrAgentBinding):
		httpserver.WriteError(w, 403, "permission_denied", "Agent execution is unavailable.")
	case errors.Is(err, commercial.ErrQuotaExceeded):
		httpserver.WriteError(w, 429, "agent_llm_quota_exceeded", "Insufficient AI Credits.")
	case errors.Is(err, provider.ErrMissing):
		httpserver.WriteError(w, 404, "model_not_found", "Model not found.")
	case errors.Is(err, run.ErrAgentRequest), errors.Is(err, provider.ErrInvalid), errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrCredentialMissing), errors.Is(err, provider.ErrPluginIdentity):
		httpserver.WriteError(w, 400, "invalid_model_request", "Invalid model request.")
	default:
		httpserver.WriteError(w, 500, "internal_server_error", "Agent request failed.")
	}
}

func agentStreamFailure(err error) fields {
	code, kind, message := -500, "AgentLLMInvocationError", "Agent LLM invocation failed."
	var plugin *provider.PluginError
	switch {
	case errors.Is(err, commercial.ErrQuotaExceeded):
		code, kind, message = -429, "AgentLLMQuotaExceededError", "Insufficient hosted model quota remaining."
	case errors.As(err, &plugin):
		switch plugin.Kind {
		case "InvokeRateLimitError", "InvokeAuthorizationError", "InvokeBadRequestError", "InvokeConnectionError", "InvokeServerUnavailableError":
			kind = plugin.Kind
		default:
			if plugin.Status == 429 {
				kind = "InvokeRateLimitError"
			}
		}
	}
	raw, _ := json.Marshal(map[string]string{"error_type": kind, "message": message})
	return fields{"code": code, "message": string(raw), "data": nil}
}

func (a API) agentModel(w http.ResponseWriter, r *http.Request) {
	var payload domain.AgentModelRequest
	if !agentPayload(w, r, &payload) {
		return
	}
	req, err := a.Service.PrepareAgentModel(r.Context(), payload)
	if err != nil {
		agentError(w, err)
		return
	}
	stream, err := sse.NewWriter(w)
	if err != nil {
		agentError(w, err)
		return
	}
	var writeErr error
	err = a.Service.Workflows.Client.InvokeLLM(r.Context(), req, func(chunk provider.Chunk) error {
		data, err := agentChunk(chunk)
		if err != nil {
			return err
		}
		writeErr = stream.WriteData(fields{"code": 0, "message": "", "data": data})
		return writeErr
	})
	if err != nil && writeErr == nil && r.Context().Err() == nil {
		_ = stream.WriteData(agentStreamFailure(err))
	}
}

// The Agent consumes Graphon's LLMResultChunk. A plugin may report just
// token counts, but the downstream usage schema requires every price field.
func agentChunk(c provider.Chunk) (fields, error) {
	d := c.Delta
	delta := fields{"index": d.Index, "message": d.Message, "usage": nil, "finish_reason": nil}
	if d.FinishReason != "" {
		delta["finish_reason"] = d.FinishReason
	}
	if d.Usage != nil {
		raw, err := json.Marshal(d.Usage)
		if err != nil {
			return nil, err
		}
		usage, err := provider.ReadUsage(raw)
		if err != nil {
			return nil, err
		}
		delta["usage"] = usage
	}
	data := fields{"model": c.Model, "system_fingerprint": nil, "delta": delta}
	if c.Fingerprint != "" {
		data["system_fingerprint"] = c.Fingerprint
	}
	if c.Structured != nil {
		data["structured_output"] = c.Structured
	}
	return data, nil
}

func (a API) agentTool(w http.ResponseWriter, r *http.Request) {
	var request domain.AgentToolRequest
	if !agentPayload(w, r, &request) {
		return
	}
	result, err := a.Service.InvokeAgentTool(r.Context(), request)
	switch {
	case err == nil:
		httpserver.WriteJSON(w, 200, result)
	case errors.Is(err, provider.ErrMissing):
		httpserver.WriteError(w, 404, "agent_tool_declaration_not_found", "Tool declaration not found.")
	case errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrCredentialMissing), errors.Is(err, provider.ErrPluginIdentity):
		httpserver.WriteError(w, 422, "agent_tool_credential_invalid", "Agent tool credential is invalid.")
	case errors.Is(err, provider.ErrInvalid):
		httpserver.WriteError(w, 422, "tool_parameters_invalid", "Tool parameters are invalid.")
	case errors.Is(err, domain.ErrToolCall):
		httpserver.WriteError(w, 422, "agent_tool_invoke_failed", domain.ErrToolCall.Error())
	case errors.Is(err, domain.ErrToolPermission):
		httpserver.WriteError(w, 403, "file_permission_denied", domain.ErrToolPermission.Error())
	case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrAgentApp), errors.Is(err, domain.ErrAgentTenant), errors.Is(err, run.ErrAgentBinding):
		agentError(w, err)
	default:
		httpserver.WriteError(w, 500, "agent_tool_invoke_unexpected_error", "Unexpected tool invocation error.")
	}
}

func decodeAgent(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	return readAgentBody(w, r, out, limit) == nil
}
func readAgentBody(w http.ResponseWriter, r *http.Request, out any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	err := dec.Decode(new(any))
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return domain.ErrInvalid
	}
	return err
}
