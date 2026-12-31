package usecase

import (
	"cmp"
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type ModelQuery struct {
	Type, Provider string
	Model          *string
	Offset, Limit  int
}

func (q ModelQuery) Valid() bool {
	return (q.Type == "llm" || q.Type == "text-embedding" || q.Type == "rerank") && q.Offset >= 0 && q.Limit > 0 && q.Limit <= 100
}

func (s *Service) PluginModels(ctx context.Context, scope domain.Scope, q ModelQuery) (Object, error) {
	if !q.Valid() {
		return nil, domain.ErrInvalid
	}
	var filter domain.ID
	var err error
	if q.Provider != "" {
		filter, err = domain.ModelID(q.Provider)
		if err != nil {
			return nil, err
		}
	}
	w, err := s.Workspace(ctx, scope)
	if err != nil {
		return nil, err
	}
	installs, err := s.Daemon.ModelInstallations(ctx, scope.Tenant)
	if err != nil {
		return nil, err
	}
	identities := map[string]string{}
	for _, i := range installs {
		if prev, ok := identities[i.Plugin]; ok && prev != i.Identifier {
			return nil, domain.ErrPluginIdentity
		}
		identities[i.Plugin] = i.Identifier
	}
	type model struct {
		target     domain.Target
		identifier string
		fields     Object
	}
	var rows []model
	for _, p := range w.Providers {
		if !p.Supports(q.Type) || q.Provider != "" && p.ID != filter {
			continue
		}
		models, err := s.models(ctx, w, p, q.Type, true)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			name, _ := m["model"].(string)
			if q.Model != nil && name != *q.Model {
				continue
			}
			rows = append(rows, model{domain.Target{Provider: p.ID, Type: q.Type, Model: name}, p.Identifier, m})
		}
	}
	slices.SortStableFunc(rows, func(a, b model) int {
		return cmp.Or(cmp.Compare(a.target.Provider.String(), b.target.Provider.String()), cmp.Compare(a.target.Model, b.target.Model))
	})
	start := min(q.Offset, len(rows))
	end := start + min(q.Limit, len(rows)-start)
	items := make([]Object, 0, end-start)
	for _, r := range rows[start:end] {
		id, m := r.target.Provider, r.fields
		if identities[id.Plugin] == "" || identities[id.Plugin] != r.identifier {
			return nil, domain.ErrPluginIdentity
		}
		var limits Object
		if q.Model != nil && *q.Model != "" && q.Type == "llm" {
			bound, err := s.resolve(ctx, w, r.target, runtimePolicy)
			if err != nil {
				return nil, err
			}
			schema, err := s.Daemon.Schema(ctx, bound)
			if err != nil {
				return nil, err
			}
			limits = domain.InvokableTokenLimits(schema)
		}
		features := m["features"]
		if features == nil {
			features = []string{}
		}
		caps := Object{"deprecated": m["deprecated"], "features": features, "fetchFrom": m["fetch_from"], "modelProperties": m["model_properties"], "modelType": q.Type, "status": "active"}
		items = append(items, Object{"plugin_id": id.Plugin, "plugin_unique_identifier": r.identifier, "provider": id.Name, "model": r.target.Model, "model_type": q.Type, "capabilities": caps, "token_limits": limits})
	}
	page := Object{"items": items, "next_offset": nil}
	if end < len(rows) {
		page["next_offset"] = end
	}
	return page, nil
}

// PluginModel resolves credentials using only the tenant state. Business
// attribution is restricted to known values and cannot override user IDs.
func (s *Service) PluginModel(ctx context.Context, scope domain.Scope, target domain.Target, appType, creator any) (domain.Model, error) {
	if target.Model == "" || !target.Valid() {
		return domain.Model{}, domain.ErrInvalid
	}
	m, err := s.Resolve(ctx, scope, target)
	if err != nil {
		return domain.Model{}, err
	}
	m.AppType = "unknown"
	switch appType {
	case "chatbot", "chatflow", "workflow", "agent", "agent_v2", "completion", "channel", "rag_pipeline", "new_rag":
		m.AppType = appType.(string)
	}
	switch creator {
	case nil:
		m.CreatedBy = "plugin_api"
	case "app", "agent_node", "build_draft", "skill_builder", "conversation_name", "suggested_questions", "workflow_generation", "workflow_instruction_suggestions", "rule_config", "code_generation", "qa_document", "structured_output", "instruction_modification", "knowledge_retrieval", "knowledge_indexing", "tool", "audio", "moderation", "plugin_api", "evaluation":
		m.CreatedBy = creator.(string)
	default:
		m.CreatedBy = "unknown"
	}
	return m, nil
}
