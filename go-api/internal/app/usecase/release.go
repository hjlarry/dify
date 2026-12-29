package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type WorkflowResources interface {
	CheckModel(context.Context, provider.Scope, provider.Target) error
	CheckToolPolicy(context.Context, provider.Scope, string, string) error
}

func (s *Service) WorkflowIssues(ctx context.Context, sc domain.Scope, mode string, doc *domain.WorkflowDocument) ([]domain.GraphIssue, error) {
	issues := domain.CheckGraph(doc.Graph, mode)
	if len(issues) > 0 && issues[0].Code == "graph_invalid" {
		return issues, nil
	}
	resources, err := s.resourceIssues(ctx, sc, doc)
	if err != nil {
		return nil, err
	}
	return append(issues, resources...), nil
}

// Share successful lookups only within this request. Never retain credentials
// in the release report or return a raw upstream error to the caller.
func (s *Service) resourceIssues(ctx context.Context, sc domain.Scope, doc *domain.WorkflowDocument) ([]domain.GraphIssue, error) {
	scope := provider.Scope{Tenant: sc.Tenant, Account: sc.Account}
	env := map[string]any{}
	for _, v := range doc.Environment {
		if v.Type == "llm" {
			env[v.Name] = v.Value
		}
	}
	checked := map[provider.Target]bool{}
	model := func(name, model string) string {
		id, err := provider.ParseID(name)
		target := provider.Target{Provider: id, Type: "llm", Model: model}
		if err == nil {
			if checked[target] {
				return ""
			}
			if s.Resources == nil {
				err = provider.ErrCredentials
			} else {
				err = s.Resources.CheckModel(ctx, scope, target)
			}
		}
		if err == nil {
			checked[target] = true
			return ""
		}
		reason := "Provider credentials unavailable."
		switch {
		case errors.Is(err, provider.ErrMissing), errors.Is(err, provider.ErrPluginIdentity):
			reason = fmt.Sprintf("Model %s not found for provider %s", model, name)
		case errors.Is(err, commercial.ErrCredentialDenied):
			reason = commercial.ErrCredentialDenied.Error()
		case errors.Is(err, commercial.ErrCredentialCheck):
			reason = commercial.ErrCredentialCheck.Error()
		}
		return fmt.Sprintf("Failed to validate LLM model configuration (provider: %s, model: %s): %s", name, model, reason)
	}
	tool := func(name, id string) string {
		if name == "" || s.Auth.Config.Edition != "ENTERPRISE" {
			return ""
		}
		if s.Resources == nil {
			return commercial.ErrCredentialCheck.Error()
		}
		err := s.Resources.CheckToolPolicy(ctx, scope, name, id)
		switch {
		case err == nil:
			return ""
		case errors.Is(err, provider.ErrCredentialMissing), errors.Is(err, provider.ErrInvalid):
			return fmt.Sprintf("Credential with id %s for provider %s not found.", id, name)
		case errors.Is(err, commercial.ErrCredentialDenied):
			return commercial.ErrCredentialDenied.Error()
		default:
			return commercial.ErrCredentialCheck.Error()
		}
	}
	var issues []domain.GraphIssue
	nodes, _ := doc.Graph["nodes"].([]any)
	for _, raw := range nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := nodeObject(raw)
		if n["type"] == "custom-note" {
			continue
		}
		id := nodeText(n["id"])
		data := nodeObject(n["data"])
		var msg string
		switch data["type"] {
		case "llm":
			var config map[string]any
			config, msg = releaseModel(data, env)
			if msg == "" {
				name, selected := nodeText(config["provider"]), nodeText(config["name"])
				if name == "" || selected == "" {
					msg = "Node " + id + " (llm): Missing provider or model configuration"
				} else {
					msg = model(name, selected)
				}
			}
		case "tool":
			if source, ok := data["credential_source"]; !ok || source == "workspace" {
				msg = tool(nodeText(data["provider_id"]), nodeText(data["credential_id"]))
			}
		case "agent":
			params := nodeObject(data["agent_parameters"])
			config := nodeObject(nodeObject(params["model"])["value"])
			name, selected := nodeText(config["provider"]), nodeText(config["model"])
			if name != "" && selected != "" {
				msg = model(name, selected)
			}
			tools, _ := nodeObject(params["tools"])["value"].([]any)
			for _, raw := range tools {
				if msg != "" {
					break
				}
				t := nodeObject(raw)
				msg = tool(nodeText(t["provider_name"]), nodeText(t["credential_id"]))
			}
		}
		if msg != "" {
			issues = append(issues, domain.GraphIssue{Code: "resource_unavailable", Severity: "warning", Message: msg, NodeID: &id, Loc: []any{"nodes", id}})
		}
	}
	return issues, ctx.Err()
}

func nodeText(v any) string           { s, _ := v.(string); return s }
func nodeObject(v any) map[string]any { m, _ := v.(map[string]any); return m }

func releaseModel(data, environment map[string]any) (map[string]any, string) {
	config := nodeObject(data["model"])
	selector, _ := data["model_selector"].([]any)
	// Pre-environment drafts can refer to a Start input here. Like the
	// execution host, those nodes keep their static model.
	if data["model_selector"] == nil || len(selector) > 0 && selector[0] != "env" {
		return config, ""
	}
	if len(selector) != 2 || nodeText(selector[1]) == "" {
		return nil, "LLM model selector must have the form ['env', '<variable-name>']"
	}
	name := nodeText(selector[1])
	selected := nodeObject(environment[name])
	if selected == nil {
		return nil, fmt.Sprintf("LLM environment variable '%s' was not found or is not an LLM variable", name)
	}
	if nodeText(selected["mode"]) != nodeText(config["mode"]) {
		return nil, fmt.Sprintf("LLM environment variable '%s' uses mode '%s', but the referencing node uses mode '%s'", name, nodeText(selected["mode"]), nodeText(config["mode"]))
	}
	return selected, ""
}
