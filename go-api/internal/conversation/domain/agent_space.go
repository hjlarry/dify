package domain

import (
	"encoding/json"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type AgentContext struct {
	AgentCaller
	ModeName  string          `json:"agent_mode"`
	Kind      string          `json:"agent_config_version_kind"`
	Trace     string          `json:"trace_id"`
	Tracing   json.RawMessage `json:"tracing"`
	Authority json.RawMessage `json:"agent_call_authority"`
	Temporary json.RawMessage `json:"temporary_call"`
}

type AgentSpaceScope struct {
	Context  AgentContext             `json:"execution_context"`
	Bindings []knowledge.SpaceBinding `json:"bindings"`
}
type AgentSpaceRequest struct {
	AgentSpaceScope
	Vision   bool                     `json:"agent_supports_vision"`
	Command  knowledge.SpaceCommand   `json:"command"`
	Citation *knowledge.SpaceCitation `json:"citation"`
}

func (s AgentSpaceScope) Principal() (knowledge.SpacePrincipal, error) {
	c := s.Context
	if !c.Valid() || c.Mode() != c.ModeName || c.Kind != "snapshot" || len(c.Authority) > 0 && string(c.Authority) != "null" || len(c.Temporary) > 0 && string(c.Temporary) != "null" {
		return knowledge.SpacePrincipal{}, knowledge.ErrSpaceContext
	}
	channel := "workflow"
	if c.Origin == "debugger" || c.Origin == "validation" {
		if c.Role != "account" {
			return knowledge.SpacePrincipal{}, knowledge.ErrSpaceDenied
		}
		channel = "interactive"
	} else if c.ModeName == "agent_app" {
		channel = "agent"
	}
	return knowledge.SpacePrincipal{Channel: channel, Caller: knowledge.Caller{Tenant: c.Tenant, App: c.App, Role: c.Role, User: c.User, Workflow: c.Workflow, Run: c.Run}}, nil
}
