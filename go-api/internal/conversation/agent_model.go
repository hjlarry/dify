package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) PrepareAgentModel(ctx context.Context, r domain.AgentModelRequest) (provider.LLMRequest, error) {
	var req provider.LLMRequest
	c, t := r.Caller, r.Target
	if !c.Valid() || t.Model == "" || t.Provider == "" || t.Messages == nil {
		return req, domain.ErrInvalid
	}
	a, err := s.modelAccess(ctx, c)
	if err != nil {
		return req, err
	}
	id, err := nodes.NativeProvider(a.Soul.Model)
	requested, parseErr := provider.ParseID(t.Provider)
	if err != nil || parseErr != nil || requested != id || t.Model != a.Soul.Model.Model {
		return req, provider.ErrMissing
	}
	target := provider.Target{Provider: id, Model: t.Model, Type: "llm"}
	if !target.Valid() {
		return req, run.ErrAgentRequest
	}
	o := a.Owner
	model, err := s.Workflows.Providers.Resolve(ctx, execution.ProviderScope(o), target)
	if err != nil {
		return req, err
	}
	if model.Tenant != o.Tenant || model.Type != target.Type || model.ID != id || model.Name != target.Model {
		return req, provider.ErrPluginIdentity
	}
	media := workflow.ModelMedia{Native: c.AgentRun, Agent: c.Agent, Snapshot: c.Snapshot, Execution: c.Execution, Child: a.Child}
	if err = s.Workflows.ResolveAgentMedia(ctx, a.Execution, media, t.Messages); err != nil {
		return req, err
	}
	model.App, model.User, model.Conversation, model.Message = o.App, o.User, o.Conversation, a.Message
	model.Metering = c.Metering()
	model.AppType, model.CreatedBy = o.Mode, "agent_node"
	switch o.Mode {
	case "advanced-chat":
		model.AppType = "chatflow"
	case "agent":
		model.AppType, model.CreatedBy = "agent_v2", "app"
	}
	if t.Parameters == nil {
		t.Parameters = provider.Object{}
	}
	// Even a non-streaming pydantic-ai request consumes the gateway's SSE protocol.
	return provider.LLMRequest{Model: model, Messages: t.Messages, Parameters: t.Parameters, Stop: t.Stop, Tools: t.Tools, Stream: true}, nil
}
