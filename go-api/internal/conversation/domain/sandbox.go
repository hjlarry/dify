package domain

import (
	"encoding/json"
	"regexp"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type SandboxCaller struct {
	run.Principal
	Agent, CallerType, CallerID string
	Run, Node, Execution        string
}

type SandboxBinding struct {
	Agent, Version, Kind, Ref string
}

func (c SandboxCaller) Identity(b SandboxBinding) map[string]any {
	m := map[string]any{"tenant_id": c.Tenant, "app_id": c.App, "user_from": "account", "user_id": c.User, "agent_id": b.Agent, "agent_config_version_id": b.Version, "agent_config_version_kind": b.Kind, "invoke_from": "debugger", "agent_mode": "agent_app"}
	if c.Run != "" {
		m["agent_mode"], m["workflow_run_id"], m["node_id"], m["node_execution_id"] = "workflow_run", c.Run, c.Node, c.Execution
	} else if c.CallerType == "conversation" {
		m["conversation_id"] = c.CallerID
	}
	return m
}

var branchDigest = regexp.MustCompile("^[0-9a-f]{64}$")

// A workflow may have been edited or republished since this execution.
// Rebuild its workspace key from the persisted session policy only.
func (c SandboxCaller) OwnsWorkspace(process, conversation string, actual run.AgentWorkspace) bool {
	var p map[string]any
	if json.Unmarshal([]byte(process), &p) != nil {
		return false
	}
	binding, ok := p["workflow_agent_binding_id"].(string)
	if !ok || binding == "" {
		return false
	}
	s := run.AgentScope{Owner: run.RunOwner{Run: c.Run, Conversation: conversation}, Node: c.Node, Execution: c.Execution, Continue: true}
	if v, exists := p["continue_agent_session"]; exists {
		if s.Continue, ok = v.(bool); !ok {
			return false
		}
	}
	if v, exists := p["agent_session_generation"]; exists {
		if s.Generation, ok = v.(string); !ok {
			return false
		}
		if s.Generation != "" {
			id, err := uuid.Parse(s.Generation)
			if err != nil || id.String() != s.Generation {
				return false
			}
		}
	}
	if v, exists := p["agent_session_branch"]; exists {
		if s.Branch, ok = v.(string); !ok || s.Branch != "" && !branchDigest.MatchString(s.Branch) {
			return false
		}
	}
	if v := p["workflow_tool_invocation_id"]; v != nil {
		if s.ToolInvocation, ok = v.(string); !ok || s.ToolInvocation == "" {
			return false
		}
	}
	return actual == s.Workspace(binding)
}
