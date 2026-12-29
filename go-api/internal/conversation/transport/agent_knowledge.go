package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) agentKnowledge(w http.ResponseWriter, r *http.Request) {
	var req domain.AgentKnowledgeRequest
	if !agentPayload(w, r, &req) {
		return
	}
	result, err := a.Service.AgentKnowledge(r.Context(), req)
	if err != nil {
		var rejection *identity.Rejection
		switch {
		case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrAgentApp), errors.Is(err, domain.ErrAgentTenant):
			agentError(w, err)
		case errors.Is(err, domain.ErrDatasetMissing):
			httpserver.WriteError(w, 404, "dataset_not_found", err.Error())
		case errors.Is(err, domain.ErrDatasetTenant):
			httpserver.WriteError(w, 403, "dataset_tenant_mismatch", err.Error())
		case errors.Is(err, knowledge.ErrRetrievalRate):
			httpserver.WriteError(w, 429, "knowledge_rate_limited", knowledge.ErrRetrievalRate.Message)
		case errors.Is(err, knowledge.ErrExternalRetrieval):
			httpserver.WriteError(w, 502, "external_knowledge_failed", "External knowledge retrieval failed.")
		case errors.As(err, &rejection) && rejection.Status == 400:
			httpserver.WriteError(w, 422, "retrieval_config_invalid", rejection.Message)
		case errors.As(err, &rejection) && rejection.Status < 500:
			httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
		default:
			httpserver.WriteError(w, 500, "knowledge_retrieve_failed", "Knowledge retrieval failed.")
		}
		return
	}
	// This endpoint predates token timing fields in the plugin usage format.
	raw, err := json.Marshal(result.Usage)
	u, parseErr := provider.ReadUsage(raw)
	if err != nil || parseErr != nil {
		httpserver.WriteError(w, 500, "knowledge_retrieve_failed", "Invalid model usage.")
		return
	}
	httpserver.WriteJSON(w, 200, fields{"results": result.Sources, "usage": fields{
		"prompt_tokens": u.Prompt, "completion_tokens": u.Completion, "total_tokens": u.Total,
		"prompt_unit_price": u.PromptUnitPrice, "prompt_price_unit": u.PromptPriceUnit, "prompt_price": u.PromptPrice,
		"completion_unit_price": u.CompletionUnitPrice, "completion_price_unit": u.CompletionPriceUnit, "completion_price": u.CompletionPrice,
		"total_price": u.TotalPrice, "currency": u.Currency, "latency": u.Latency,
	}})
}

func agentSpaceError(w http.ResponseWriter, err error) {
	var rejection *identity.Rejection
	if !errors.As(err, &rejection) {
		rejection = knowledge.ErrSpaceDisabled
	}
	httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
}
func (a API) agentSpace(w http.ResponseWriter, r *http.Request) {
	var req domain.AgentSpaceRequest
	if !decodeAgent(w, r, &req, 1<<20) {
		agentSpaceError(w, knowledge.ErrSpaceRequest)
		return
	}
	result, err := a.Service.PrepareAgentSpace(r.Context(), req)
	if err != nil {
		agentSpaceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, result)
}

func (a API) agentInvestigation(w http.ResponseWriter, r *http.Request) {
	var report domain.AgentInvestigation
	if !decodeAgent(w, r, &report, 5<<20) {
		agentSpaceError(w, knowledge.ErrInvalidReport)
		return
	}
	if err := a.Service.QueueInvestigation(r.Context(), report); err != nil {
		agentSpaceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 202, fields{"accepted": true})
}
