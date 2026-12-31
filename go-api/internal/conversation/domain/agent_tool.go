package domain

import (
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentToolRequest struct {
	Caller struct {
		AgentCaller
		Trace     string             `json:"trace_session_id"`
		Authority *run.FileAuthority `json:"agent_call_authority"`
	} `json:"caller"`
	Tool struct {
		Provider   string          `json:"provider_type"`
		ID         string          `json:"provider_id"`
		Name       string          `json:"tool_name"`
		Credential string          `json:"credential_id"`
		Parameters provider.Object `json:"tool_parameters"`
		Runtime    provider.Object `json:"runtime_parameters"`
	} `json:"tool"`
}
type AgentObservation struct {
	Messages []provider.ToolMessage `json:"messages"`
	Text     string                 `json:"observation"`
	Metadata provider.Object        `json:"metadata"`
}

var (
	ErrToolCall       = errtext.New("Agent tool invocation failed.")
	ErrToolPermission = errtext.New("File permission denied.")
)
