package usecase

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// CheckDSL inspects only the graph, so missing app metadata and an unknown
// import version don't hide graph errors. A target fixes the required mode.
func (s *Service) CheckDSL(ctx context.Context, sc domain.Scope, raw string) ([]domain.GraphIssue, error) {
	var data map[string]any
	if err := dsl.Decode([]byte(raw), &data); err != nil {
		message := err.Error()
		if err == dsl.ErrYAML {
			message = "The DSL must be a YAML mapping"
		}
		return nil, identity.Reject(400, "bad_request", message)
	}
	app, _ := data["app"].(map[string]any)
	mode, _ := app["mode"].(string)
	if sc.App != "" {
		var err error
		mode, err = s.importTargetMode(ctx, sc)
		if err != nil {
			return nil, err
		}
	}
	if mode != "workflow" && mode != "advanced-chat" {
		return nil, identity.Reject(400, "bad_request", "Only workflow or advanced-chat DSLs can be checked")
	}
	workflow, _ := data["workflow"].(map[string]any)
	graph, _ := workflow["graph"].(map[string]any)
	doc := domain.WorkflowDocument{Graph: graph}
	if raw := workflow["environment_variables"]; raw != nil {
		items, ok := raw.([]any)
		if !ok {
			return nil, identity.Reject(400, "bad_request", "workflow.environment_variables must be a list of mappings")
		}
		for _, item := range items {
			fields, ok := item.(map[string]any)
			if !ok {
				return nil, identity.Reject(400, "bad_request", "workflow.environment_variables must be a list of mappings")
			}
			name, _ := fields["name"].(string)
			typ, _ := fields["value_type"].(string)
			if name != "" && typ == "" {
				return nil, identity.Reject(400, "bad_request", "missing value type")
			}
			v := domain.Variable{Name: name, Type: typ, Value: fields["value"]}
			if err := v.Normalize("env"); err != nil {
				return nil, identity.Reject(400, "bad_request", err.Error())
			}
			doc.Environment = append(doc.Environment, v)
		}
	}
	return s.WorkflowIssues(ctx, sc, mode, &doc)
}

func (s *Service) importTargetMode(ctx context.Context, sc domain.Scope) (string, error) {
	if uuid.Validate(sc.App) != nil {
		return "", domain.ErrMissing
	}
	target, err := s.Detail(ctx, sc)
	if err != nil {
		return "", err
	}
	mode, _ := target["mode"].(string)
	return mode, nil
}
