package domain

import (
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

func AgentPermissionDenied(m map[string]any) bool {
	permission, _ := m["permission"].(map[string]any)
	if permission["allowed"] == false {
		return true
	}
	for _, status := range []any{agentField(permission, "status", "state"), m["authorization_status"], m["permission_status"], m["status"]} {
		switch status {
		case "unauthorized", "denied", "forbidden", "invalid", "unavailable":
			return true
		}
	}
	return false
}
func AgentCommandApproved(m map[string]any) bool {
	dangerous := m["dangerous"] == true || m["dangerous_command"] == true || m["requires_confirmation"] == true || m["risk_level"] == "dangerous"
	return !dangerous || m["dangerous_acknowledged"] == true || m["dangerous_accepted"] == true || m["risk_accepted"] == true || m["approved"] == true
}

func AgentCLISetup(m map[string]any) (string, []string) {
	name := agentField(m, "name", "tool_name", "label")
	commands := []string{}
	list, _ := m["install_commands"].([]any)
	for _, v := range list {
		if cmd, ok := v.(string); ok && strings.TrimSpace(cmd) != "" {
			commands = append(commands, cmd)
		}
	}
	for _, key := range []string{"install_command", "install", "setup_command", "command"} {
		if cmd, ok := m[key].(string); ok && strings.TrimSpace(cmd) != "" {
			commands = append(commands, cmd)
		}
	}
	return name, commands
}

var agentShellIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// CLI tools and the Agent share one shell namespace. A draft can be
// incomplete, but a published version cannot rely on last-writer wins.
func (s AgentSoul) ValidateShell() error {
	names := map[string]bool{}
	validate := func(label string, variables, secrets []map[string]any) error {
		for i, list := range [][]map[string]any{variables, secrets} {
			for _, entry := range list {
				key := agentField(entry, "name", "key", "env_name", "variable")
				if key == "" {
					continue
				}
				if !agentShellIdentifier.MatchString(key) {
					return errtext.Errorf("env/secret name '%s' must be a valid shell identifier (^[A-Za-z_][A-Za-z0-9_]*$).", key)
				}
				if i == 1 && AgentPermissionDenied(entry) {
					return errtext.Errorf("secret reference '%s' is not authorized for %s.", key, label)
				}
				if names[key] {
					return errtext.Errorf("duplicate env/secret name '%s': environment variables and secret references share the shell namespace.", key)
				}
				names[key] = true
			}
		}
		return nil
	}
	if err := validate("agent", s.Env.Variables, s.Env.Secrets); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, tool := range s.Tools.CLI {
		id, _ := tool["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		if ids[id] {
			return errtext.Errorf("duplicate CLI tool id '%s': cli_tool mention references require unique ids.", id)
		}
		ids[id] = true
	}
	for _, tool := range s.Tools.CLI {
		if tool["enabled"] == false {
			continue
		}
		name, commands := AgentCLISetup(tool)
		if name == "" && len(commands) == 0 {
			return errtext.Errorf("an enabled CLI tool must declare a name or an install command.")
		}
		if AgentPermissionDenied(tool) || tool["pre_authorized"] == false {
			return errtext.Errorf("an enabled CLI tool is not authorized for runtime bootstrap.")
		}
		if !AgentCommandApproved(tool) {
			return errtext.Errorf("a dangerous CLI tool command must be explicitly acknowledged before save.")
		}
		if name == "" {
			name = "<unnamed>"
		}
		env, _ := tool["env"].(map[string]any)
		if err := validate("CLI tool '"+name+"'", AgentShellEntries(env, "variables"), AgentShellEntries(env, "secret_refs")); err != nil {
			return err
		}
	}
	return nil
}

func AgentShellEntries(env map[string]any, key string) []map[string]any {
	items, _ := env[key].([]any)
	var list []map[string]any
	for _, raw := range items {
		if item, ok := raw.(map[string]any); ok {
			list = append(list, item)
		}
	}
	return list
}
