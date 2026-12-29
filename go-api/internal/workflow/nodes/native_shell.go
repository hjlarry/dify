package nodes

import (
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var shellName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]{0,254}$`)

func firstName(m engine.Fields, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func shellDenied(m engine.Fields) bool {
	permission, _ := m["permission"].(engine.Fields)
	if permission["allowed"] == false {
		return true
	}
	for _, status := range []any{firstName(permission, "status", "state"), m["authorization_status"], m["permission_status"], m["status"]} {
		switch status {
		case "unauthorized", "denied", "forbidden", "invalid", "unavailable":
			return true
		}
	}
	return false
}
func shellAllowed(m engine.Fields) bool {
	if m["enabled"] == false || m["pre_authorized"] == false || shellDenied(m) {
		return false
	}
	dangerous := m["dangerous"] == true || m["dangerous_command"] == true || m["requires_confirmation"] == true || m["risk_level"] == "dangerous"
	return !dangerous || m["dangerous_acknowledged"] == true || m["dangerous_accepted"] == true || m["risk_accepted"] == true || m["approved"] == true
}

func shellEnv(vars, secrets []engine.Fields) (engine.Fields, error) {
	env, refs := []engine.Fields{}, []engine.Fields{}
	for i, list := range [][]engine.Fields{vars, secrets} {
		for _, item := range list {
			name := firstName(item, "name", "key", "env_name", "variable")
			if name == "" {
				continue
			}
			if !shellName.MatchString(name) || shellDenied(item) {
				return nil, domain.ErrAgentRequest
			}
			value := item["value"]
			if i == 1 {
				if s, _ := value.(string); s == "" {
					if ref := firstName(item, "ref", "credential_id", "provider_credential_id", "id"); ref != "" {
						refs = append(refs, engine.Fields{"name": name, "ref": ref})
					}
					continue
				}
			}
			if value == nil {
				value = item["default"]
			}
			text := ""
			if value != nil {
				v, err := engine.NewValue(value)
				if err != nil {
					return nil, domain.ErrAgentRequest
				}
				text = v.Diagnostic()
			}
			env = append(env, engine.Fields{"name": name, "value": text})
		}
	}
	return engine.Fields{"env": env, "secret_refs": refs}, nil
}

func shellEntries(env engine.Fields, key string) []engine.Fields {
	items, _ := env[key].([]any)
	var list []engine.Fields
	for _, raw := range items {
		if item, ok := raw.(engine.Fields); ok {
			list = append(list, item)
		}
	}
	return list
}

// NativeShell only describes sandbox setup. Commands and environment are sent
// to the deployment's Agent runtime and never executed by the API or worker.
func NativeShell(s domain.AgentSoul, token string) (engine.Fields, error) {
	config, err := shellEnv(s.Env.Variables, s.Env.Secrets)
	if err != nil {
		return nil, err
	}
	tools := []engine.Fields{}
	for _, m := range s.Tools.CLI {
		if !shellAllowed(m) {
			continue
		}
		name := firstName(m, "name", "tool_name", "label")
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
		if name == "" && len(commands) == 0 {
			continue
		}
		env, _ := m["env"].(engine.Fields)
		tool, err := shellEnv(shellEntries(env, "variables"), shellEntries(env, "secret_refs"))
		if err != nil {
			return nil, err
		}
		tool["name"], tool["install_commands"] = optionalAgentString(name), commands
		tools = append(tools, tool)
	}
	config["cli_tools"] = tools
	config["runtime"] = "runtime"
	config["execution_context"] = "execution_context"
	if token != "" {
		config["difyctl_token"] = token
	}
	return config, nil
}
