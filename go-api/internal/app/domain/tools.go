package domain

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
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
	if complete {
		if problems := toolConfiguration(data); len(problems) > 0 {
			return toolIssue(id, problems[0].field, problems[0].message)
		}
	}
	return nil
}

type toolProblem struct{ field, message string }

// Incomplete tool authentication is allowed when editing. Publishing needs
// all supplied fields to agree with the selected credential source.
func toolConfiguration(data map[string]any) []toolProblem {
	source := text(data["credential_source"])
	if source == "" {
		source = "workspace"
	}
	auth := obj(data["end_user_auth"])
	var problems []toolProblem
	add := func(field, message string) { problems = append(problems, toolProblem{field, message}) }
	if source != "end_user" && auth != nil {
		add("end_user_auth", "Only EndUser nodes can declare authentication settings.")
	}
	if source != "reuse_node" && data["reuse_node_id"] != nil {
		add("reuse_node_id", "Only reuse nodes can reference another node.")
	}
	if source == "workspace" {
		return problems
	}
	if data["credential_id"] != nil {
		add("credential_id", "Only workspace nodes can bind a production credential.")
	}
	if data["provider_type"] != "builtin" && data["provider_type"] != "plugin" {
		add("provider_type", "EndUser authentication and reuse require a builtin or plugin tool provider.")
	}
	for _, key := range []string{"provider_id", "tool_name"} {
		if strings.TrimSpace(text(data[key])) == "" {
			add(key, "Field is required.")
		}
	}
	if source == "reuse_node" {
		if strings.TrimSpace(text(data["reuse_node_id"])) == "" {
			add("reuse_node_id", "A reuse target is required.")
		}
		if data["test_credential_id"] != nil {
			add("test_credential_id", "Reuse nodes inherit the target's test credential.")
		}
		return problems
	}
	if auth == nil {
		add("end_user_auth", "EndUser authentication is required.")
		return problems
	}
	methods, _ := auth["allowed_credential_types"].([]any)
	if len(methods) == 0 {
		add("end_user_auth.allowed_credential_types", "At least one authentication method is required.")
	}
	if strings.TrimSpace(text(auth["purpose"])) == "" {
		add("end_user_auth.purpose", "Field is required.")
	}
	if slices.Contains(methods, "oauth2") {
		if auth["oauth_client_type"] == nil {
			add("end_user_auth.oauth_client_type", "An OAuth client type is required.")
		}
	} else if auth["oauth_client_type"] != nil {
		add("end_user_auth.oauth_client_type", "Only OAuth authentication can select a client type.")
	}
	return problems
}

// Compare local builtins before expanding plugin shorthand. A builtin named
// time and a plugin exposing a tool provider called time are distinct.
func sameToolProvider(data, other map[string]any) bool {
	if text(data["provider_type"]) != text(other["provider_type"]) {
		return false
	}
	a, b := text(data["provider_id"]), text(other["provider_id"])
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if data["provider_type"] == "builtin" {
		local := func(name string) bool {
			return name == "audio" || name == "code" || name == "time" || name == "webscraper"
		}
		if local(a) || local(b) {
			return false
		}
	}
	left, err := provider.ToolID(a)
	if err != nil {
		return false
	}
	right, err := provider.ToolID(b)
	return err == nil && left == right
}

func (g Graph) reuseProblem(id string, data map[string]any) string {
	target := text(data["reuse_node_id"])
	other := g.nodes[target]
	prefix := "Reuse target " + graphLiteral(target)
	switch {
	case target == id:
		return "A node cannot reuse its own authentication."
	case other == nil:
		return prefix + " does not exist."
	case other["type"] != "tool" || validateTool(target, other, false) != nil:
		return prefix + " must be a tool node with valid authentication settings."
	case other["credential_source"] == "reuse_node":
		return prefix + " must configure authentication directly."
	case len(toolConfiguration(other)) > 0:
		return prefix + " has incomplete authentication settings."
	case !sameToolProvider(data, other):
		return prefix + " must use the same provider type, plugin, and provider."
	}
	return ""
}

func (g Graph) checkReuse(id string, data map[string]any) error {
	if reason := g.reuseProblem(id, data); reason != "" {
		return toolIssue(id, "reuse_node_id", reason)
	}
	return nil
}

// ToolSource groups nodes that use the same explicit authentication source.
// A workspace root can be outside a partial run, as can a test selection.
type ToolSource struct {
	Node                         string
	Nodes                        []string
	Provider, ProviderType, Tool string
	EndUser                      bool
	Credential, TestCredential   string
	Allowed                      []string
}

// ToolSources checks only the requested run and its direct authentication
// roots. Other incomplete nodes in a draft don't block a single-node test.
func (g Graph) ToolSources(selected string) ([]ToolSource, error) {
	ids := g.order
	if selected != "" {
		data, ok := g.nodes[selected]
		if !ok {
			return nil, Invalid("Test node not found.")
		}
		ids = []string{selected}
		if data["type"] == "loop" || data["type"] == "iteration" {
			children := map[string][]string{}
			nodes, _ := g.body["nodes"].([]any)
			for _, v := range nodes {
				node := obj(v)
				if node["type"] == "custom-note" {
					continue
				}
				id := text(node["id"])
				data := obj(node["data"])
				for _, p := range []string{text(node["parentId"]), text(data["iteration_id"]), text(data["loop_id"])} {
					if p != "" {
						children[p] = append(children[p], id)
					}
				}
			}
			seen := map[string]bool{selected: true}
			for i := 0; i < len(ids); i++ {
				for _, child := range children[ids[i]] {
					if !seen[child] {
						seen[child] = true
						ids = append(ids, child)
					}
				}
			}
		}
	}
	roots := map[string]*ToolSource{}
	for _, id := range ids {
		data := g.nodes[id]
		if data["type"] != "tool" || data["credential_source"] == nil || data["credential_source"] == "workspace" {
			continue
		}
		invalid := func() error { return Invalid("Invalid test authentication configuration for node " + id + ".") }
		if err := validateTool(id, data, true); err != nil {
			return nil, invalid()
		}
		rootID, root := id, data
		if data["credential_source"] == "reuse_node" {
			if err := g.checkReuse(id, data); err != nil {
				return nil, invalid()
			}
			rootID = text(data["reuse_node_id"])
			root = g.nodes[rootID]
			if err := validateTool(rootID, root, true); err != nil {
				return nil, invalid()
			}
		}
		src := roots[rootID]
		if src == nil {
			src = &ToolSource{Node: rootID, Provider: text(root["provider_id"]), ProviderType: text(root["provider_type"]), Tool: text(root["tool_name"]), Credential: text(root["credential_id"]), EndUser: root["credential_source"] == "end_user"}
			if src.EndUser {
				src.TestCredential = text(root["test_credential_id"])
				allowed, _ := obj(root["end_user_auth"])["allowed_credential_types"].([]any)
				for _, method := range allowed {
					src.Allowed = append(src.Allowed, text(method))
				}
			}
			roots[rootID] = src
		}
		src.Nodes = append(src.Nodes, id)
	}
	result := make([]ToolSource, 0, len(roots))
	for _, id := range slices.Sorted(maps.Keys(roots)) {
		src := roots[id]
		slices.Sort(src.Nodes)
		src.Nodes = slices.Compact(src.Nodes)
		result = append(result, *src)
	}
	return result, nil
}
