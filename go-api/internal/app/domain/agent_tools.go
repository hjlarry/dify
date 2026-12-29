package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var agentToolRemedy = map[string]string{
	"agent_tool_declaration_not_found":     "Restore the provider or remove this tool.",
	"agent_tool_action_not_found":          "Replace or remove the unavailable operation.",
	"agent_tool_catalog_unavailable":       "Tool declarations are temporarily unavailable. Retry validation.",
	"agent_tool_name_duplicated":           "Remove or replace the duplicate tool.",
	"agent_tool_knowledge_space_required":  "Bind an Agent Knowledge Base before using the research tool.",
	"agent_tool_runtime_parameter_missing": "Configure the required tool setting.",
	"agent_tool_parameter_unsupported":     "Unsupported Agent tool setting. Remove or replace this tool.",
	"agent_tool_no_options":                "Configure an available model or option in this workspace.",
	"agent_tool_option_invalid":            "Select an available option instead of the saved value.",
	"agent_tool_default_invalid":           "The declared default is invalid. Select a valid option or remove the tool.",
	"agent_tool_selector_invalid":          "Select a valid model or app.",
	"agent_tool_config_invalid":            "Correct the tool setting.",
	"agent_tool_options_pending":           "Dynamic options could not be verified. Refresh the options and retry.",
}

type AgentToolIssue struct {
	Code         string  `json:"code"`
	Severity     string  `json:"severity"`
	ProviderType string  `json:"provider_type"`
	ProviderID   string  `json:"provider_id"`
	Tool         *string `json:"tool_name"`
	Parameter    *string `json:"parameter"`
	Retryable    bool    `json:"retryable"`
	Remediation  string  `json:"remediation"`
}

type ComposerValidation struct {
	ComposerFindings
	Result string           `json:"result"`
	Issues []AgentToolIssue `json:"tool_issues,omitempty"`
	Errors []string         `json:"errors"`
}

func (v ComposerValidation) RequireValid() error {
	for _, item := range v.Issues {
		if item.Severity != "error" {
			continue
		}
		var location []string
		for _, p := range []*string{item.Tool, item.Parameter} {
			if p != nil {
				location = append(location, *p)
			}
		}
		if len(location) == 0 {
			location = append(location, "provider")
		}
		return ComposerError(item.Code + ": " + strings.Join(location, ".") + " — " + item.Remediation)
	}
	return nil
}

type agentToolKey struct{ kind, id string }

func providerKey(tool map[string]any) agentToolKey {
	id := text(tool["provider_id"])
	if id == "" {
		id = text(tool["plugin_id"]) + "/" + text(tool["provider"])
	}
	return agentToolKey{text(tool["provider_type"]), id}
}

func (v *ComposerValidation) report(key agentToolKey, name, param, code string) {
	item := AgentToolIssue{Code: code, Severity: "error", ProviderType: key.kind, ProviderID: key.id, Remediation: agentToolRemedy[code]}
	if name != "" {
		item.Tool = &name
	}
	if param != "" {
		item.Parameter = &param
	}
	item.Retryable = code == "agent_tool_catalog_unavailable" || code == "agent_tool_options_pending"
	if code == "agent_tool_options_pending" {
		item.Severity = "warning"
	} else {
		v.Result = "invalid"
		v.Errors = append(v.Errors, code)
	}
	v.Issues = append(v.Issues, item)
}

// Each provider is read once per check, including failures. An explicit
// operation overrides only that entry of a provider-wide selection.
func (c AgentComposer) CheckTools(lookup func(kind, id string) (provider.AgentCatalog, error)) ComposerValidation {
	v := ComposerValidation{ComposerFindings: c.Findings(), Result: "success", Errors: []string{}}
	type declaration struct {
		actions []provider.AgentAction
		problem string
	}
	catalog := map[agentToolKey]declaration{}
	explicit := map[agentToolKey]map[string]bool{}
	for _, t := range c.Config.Tools.Dify {
		if name := text(t["tool_name"]); name != "" {
			key := providerKey(t)
			if explicit[key] == nil {
				explicit[key] = map[string]bool{}
			}
			explicit[key][name] = true
		}
	}
	exposed := map[string]bool{}
	for _, t := range c.Config.Tools.Dify {
		key := providerKey(t)
		name := text(t["tool_name"])
		decl, ok := catalog[key]
		if !ok {
			result, err := lookup(key.kind, key.id)
			decl.actions = result.Actions
			if errors.Is(err, provider.ErrMissing) {
				decl.problem = "agent_tool_declaration_not_found"
			} else if err != nil {
				decl.problem = "agent_tool_catalog_unavailable"
			}
			catalog[key] = decl
		}
		if decl.problem != "" {
			v.report(key, name, "", decl.problem)
			continue
		}
		if name == "" && len(decl.actions) == 0 {
			v.report(key, "", "", "agent_tool_action_not_found")
			continue
		}
		actions := decl.actions
		var input map[string]any
		if name != "" {
			input = obj(t["runtime_parameters"])
			i := slices.IndexFunc(actions, func(a provider.AgentAction) bool { return a.Name == name })
			if i < 0 {
				if exposed[name] {
					v.report(key, name, "", "agent_tool_name_duplicated")
				}
				exposed[name] = true
				v.report(key, name, "", "agent_tool_action_not_found")
				continue
			}
			actions = actions[i : i+1]
		}
		for _, action := range actions {
			if name == "" && explicit[key][action.Name] {
				continue
			}
			research := key.kind == "builtin" && key.id == "knowledge_fs" && action.Name == "create_research_task"
			count := 1
			if research {
				count = max(1, len(c.Spaces))
			}
			duplicate := false
			for i := 1; i <= count; i++ {
				visible := action.Name
				if count > 1 {
					visible = fmt.Sprintf("%s_%d", visible, i)
				}
				duplicate = duplicate || exposed[visible]
				exposed[visible] = true
			}
			if duplicate {
				v.report(key, action.Name, "", "agent_tool_name_duplicated")
			}
			if research {
				if len(c.Spaces) == 0 {
					v.report(key, action.Name, "resource", "agent_tool_knowledge_space_required")
					continue
				}
				action.Parameters = slices.DeleteFunc(slices.Clone(action.Parameters), func(p provider.AgentParameter) bool { return p.Name == "resource" })
			}
			for _, issue := range action.CheckSettings(input) {
				v.report(key, action.Name, issue.Parameter, issue.Code)
			}
		}
	}
	return v
}
