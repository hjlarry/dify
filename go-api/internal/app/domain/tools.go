package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

func toolIssue(id, field, message string) error {
	return Invalid(fmt.Sprintf("Node %s (%s): %s", id, field, message))
}

func validateTool(id string, data map[string]any, complete bool) error {
	source := text(data["credential_source"])
	if _, ok := data["credential_source"]; !ok {
		source = "workspace"
	}
	if source != "workspace" && source != "end_user" && source != "reuse_node" {
		return toolIssue(id, "credential_source", "Unknown credential source.")
	}
	for _, field := range []string{"reuse_node_id", "test_credential_id", "credential_id"} {
		if v := data[field]; v != nil {
			val, ok := v.(string)
			if !ok || field != "credential_id" && val == "" {
				return toolIssue(id, field, "Field is required.")
			}
		}
	}
	auth := obj(data["end_user_auth"])
	methods := map[string]bool{}
	if data["end_user_auth"] != nil {
		if auth == nil {
			return toolIssue(id, "end_user_auth", "Invalid authentication settings.")
		}
		for k, v := range auth {
			if v == nil {
				continue
			}
			switch k {
			case "allowed_credential_types":
				items, ok := v.([]any)
				if !ok || len(items) > 2 {
					return toolIssue(id, "end_user_auth."+k, "Invalid authentication methods.")
				}
				for _, v := range items {
					method := text(v)
					if methods[method] || method != "api-key" && method != "oauth2" {
						return toolIssue(id, "end_user_auth."+k, "Invalid authentication method.")
					}
					methods[method] = true
				}
			case "oauth_client_type":
				if v != "default" && v != "custom" {
					return toolIssue(id, "end_user_auth."+k, "Invalid OAuth client type.")
				}
			case "purpose":
				if _, ok := v.(string); !ok || utf8.RuneCountInString(text(v)) > 50 {
					return toolIssue(id, "end_user_auth."+k, "Invalid authentication purpose.")
				}
			default:
				return toolIssue(id, "end_user_auth."+k, "Extra inputs are not permitted")
			}
		}
	}
	if !complete {
		return nil
	}
	if source != "end_user" && auth != nil {
		return toolIssue(id, "end_user_auth", "Only EndUser nodes can declare authentication settings.")
	}
	if source != "reuse_node" && data["reuse_node_id"] != nil {
		return toolIssue(id, "reuse_node_id", "Only reuse nodes can reference another node.")
	}
	if source == "workspace" {
		return nil
	}
	if data["credential_id"] != nil {
		return toolIssue(id, "credential_id", "Only workspace nodes can bind a production credential.")
	}
	if data["provider_type"] != "builtin" && data["provider_type"] != "plugin" {
		return toolIssue(id, "provider_type", "EndUser authentication and reuse require a builtin or plugin tool provider.")
	}
	for _, key := range []string{"provider_id", "tool_name"} {
		if strings.TrimSpace(text(data[key])) == "" {
			return toolIssue(id, key, "Field is required.")
		}
	}
	if source == "reuse_node" {
		if strings.TrimSpace(text(data["reuse_node_id"])) == "" {
			return toolIssue(id, "reuse_node_id", "Field is required.")
		}
		return nil
	}
	if auth == nil {
		return toolIssue(id, "end_user_auth", "EndUser authentication is required.")
	}
	if len(methods) == 0 {
		return toolIssue(id, "end_user_auth.allowed_credential_types", "At least one authentication method is required.")
	}
	if strings.TrimSpace(text(auth["purpose"])) == "" {
		return toolIssue(id, "end_user_auth.purpose", "Field is required.")
	}
	if methods["oauth2"] && auth["oauth_client_type"] == nil {
		return toolIssue(id, "end_user_auth.oauth_client_type", "An OAuth client type is required.")
	}
	if !methods["oauth2"] && auth["oauth_client_type"] != nil {
		return toolIssue(id, "end_user_auth.oauth_client_type", "Only OAuth authentication can select a client type.")
	}
	return nil
}

func (g Graph) checkReuse(id string, data map[string]any) error {
	target := text(data["reuse_node_id"])
	other := g.nodes[target]
	var reason string
	switch {
	case target == id:
		reason = "A node cannot reuse its own authentication."
	case other == nil:
		reason = "Reuse target '" + target + "' does not exist."
	case other["type"] != "tool":
		reason = "Reuse target '" + target + "' must be a tool node with valid authentication settings."
	case other["credential_source"] == "reuse_node":
		reason = "Reuse target '" + target + "' must configure authentication directly."
	case text(other["provider_type"]) != text(data["provider_type"]) || text(other["provider_id"]) != text(data["provider_id"]):
		reason = "Reuse target '" + target + "' must use the same provider type, plugin, and provider."
	default:
		return nil
	}
	return toolIssue(id, "reuse_node_id", reason)
}
