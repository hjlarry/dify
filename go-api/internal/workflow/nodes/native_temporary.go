package nodes

import (
	"context"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// BuildTemporary installs only the inherited runtime features. It has no
// parent config API, delegation capability or access to parent history.
func (r NativeRequest) BuildTemporary(ctx context.Context, models ModelRuntime, w domain.CallWork, v *domain.TemporaryConfig, p AppPrompt) (domain.AgentRunRequest, error) {
	var empty domain.AgentRunRequest
	s := r.Session
	if v == nil || w.Record.Target.Kind != "temporary" || w.Token == "" || s.Scope != w.TemporaryScope(v.Snapshot) || s.BackendRef == "" ||
		r.Resources.Delegation != nil || r.Soul.Temporary || len(r.Soul.Calls) > 0 || r.Resources.Shell == nil {
		return empty, domain.ErrCallCapture
	}
	if err := v.CheckGrants(r.Resources.Grants); err != nil {
		return empty, err
	}
	model, _, err := NativeModel(ctx, models, w.Parent.Tenant, r.Soul.Model)
	if err != nil {
		return empty, err
	}
	if model.Config["model_provider"] != v.Model.Provider || model.Config["plugin_id"] != v.Model.Plugin || model.Config["model"] != v.Model.Model {
		return empty, domain.ErrCallCapture
	}
	available, _ := model.Config["supported_modalities"].([]string)
	modes := []string{}
	for _, m := range v.Model.Modalities {
		if slices.Contains(available, m) {
			modes = append(modes, m)
		}
	}
	model.Config["supported_modalities"], model.Config["context_window_tokens"] = modes, v.Model.Window
	vision := slices.Contains(modes, "vision")
	source := w.Parent
	id := w.Record.Context
	channel := engine.Fields{"call_id": w.ID, "dispatch_token": w.Token}
	identity := engine.Fields{"tenant_id": source.Tenant, "app_id": source.App, "user_id": source.User, "user_from": source.Role, "invoke_from": v.Origin,
		"agent_id": source.Agent, "conversation_id": id, "agent_mode": v.Mode, "workflow_id": optionalAgentString(v.Workflow), "workflow_run_id": optionalAgentString(source.WorkflowRun),
		"node_id": optionalAgentString(v.Node), "node_execution_id": optionalAgentString(source.Execution), "temporary_call": channel}
	dir := "outputs/" + id
	r.Soul.Prompt.System = "Complete only the assigned task. Write files requested for delivery under " + dir + "/ in this workspace."
	if note := domain.OutputInstruction(w.Record.Format); note != "" {
		r.Soul.Prompt.System += "\n\n" + note
	}
	r.Resources.Config = engine.Fields{"skills": v.Descriptions}
	r.Resources.Shell = maps.Clone(v.Shell)
	r.Resources.Shell["output_directory"] = dir
	r.Resources.Knowledge, r.Resources.KnowledgeFS = v.Knowledge, v.Filesystem
	if v.Filesystem != nil {
		r.Soul.Knowledge.Spaces = v.Spaces
	}
	files, err := p.files(ctx, r.Soul, models, vision)
	if err != nil {
		return empty, err
	}
	req := domain.AgentRunRequest{Composition: domain.AgentComposition{Version: 2}, Key: w.AdmissionKey(), Snapshot: s.Snapshot,
		Metadata: engine.Fields{"tenant_id": source.Tenant, "app_id": source.App, "agent_id": source.Agent, "conversation_id": id}}
	user := domain.AgentLayer{Name: "agent_app_user_prompt", Config: engine.Fields{"text": p.Query, "files": files}}
	return r.compose(ctx, req, identity, model, vision, p.Files, user)
}
