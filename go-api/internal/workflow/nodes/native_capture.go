package nodes

import (
	"maps"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Grant keeps the persisted arguments (including encrypted form fields).
// Neither the prepared tool config nor its decrypted credentials are reusable.
func (t NativeTool) Grant(op domain.AgentTool) engine.Fields {
	installation, credential := "", op.Credential
	if p := t.binding.Plugin; p != nil {
		installation, credential = p.Identifier, p.CredentialID
	}
	return engine.Fields{"name": op.Name, "config": op, "credential_id": optionalAgentString(credential), "connection_id": nil, "plugin_installation": optionalAgentString(installation)}
}

// Capture uses the same model, resources and context as the parent request.
// Build an allowlist here to keep future parent layers private by default.
func (r NativeRequest) Capture(identity engine.Fields, model domain.AgentLayer, vision bool) (domain.TemporaryPlan, error) {
	res, soul := r.Resources, r.Soul
	if !soul.Temporary || res.Shell == nil || res.Config == nil || model.Name != "llm" || model.Config == nil || r.Session.SnapshotID == "" {
		return domain.TemporaryPlan{}, domain.ErrCallCapture
	}
	llm := maps.Clone(model.Config)
	delete(llm, "execution_context")
	// The stored plan precedes conversion to pydantic-ai model settings.
	settings := engine.Fields{}
	maps.Copy(settings, soul.Model.Settings)
	llm["model_settings"] = settings
	fs := maps.Clone(res.KnowledgeFS)
	if fs != nil {
		fs["agent_supports_vision"] = vision
	}
	skills, descriptions := []engine.Fields{}, []engine.Fields{}
	for _, asset := range soul.Skills {
		if !asset.Missing {
			skills = append(skills, engine.Fields{"name": asset.Name, "archive_id": asset.ID})
			descriptions = append(descriptions, asset.Metadata(true))
		}
	}
	data := engine.Fields{
		"model": llm, "source_model_provider": soul.Model.Provider, "invoke_from": r.InvokeFrom,
		"agent_mode": identity["agent_mode"], "connection_context": nil,
		"workflow_id": identity["workflow_id"], "node_id": identity["node_id"],
		"tools": append([]engine.Fields{}, res.Grants...), "knowledge": res.Knowledge, "knowledge_fs": fs,
		"knowledge_spaces": append([]engine.Fields{}, soul.Knowledge.Spaces...),
		"shell":            res.Shell, "skills": skills, "skill_descriptions": descriptions,
	}
	return domain.TemporaryPlan{Snapshot: r.Session.SnapshotID, Kind: "snapshot", Data: data}, nil
}
