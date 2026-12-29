package domain

import (
	"strconv"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type AgentModelCaller struct {
	AgentCaller
	Invocation string `json:"invocation_id"`
	AgentRun   string `json:"agent_run_id"`
	Index      int    `json:"call_index"`
	ModeName   string `json:"agent_mode"`
	Kind       string `json:"agent_config_version_kind"`
	Trace      string `json:"trace_id"`
}
type AgentModelRequest struct {
	Caller AgentModelCaller `json:"caller"`
	Target struct {
		Provider   string            `json:"provider"`
		Model      string            `json:"model"`
		Messages   []provider.Object `json:"prompt_messages"`
		Parameters provider.Object   `json:"model_parameters"`
		Tools      []provider.Object `json:"tools"`
		Stop       []string          `json:"stop"`
		Stream     bool              `json:"stream"`
	} `json:"target"`
}

func (c AgentModelCaller) Valid() bool {
	valid := c.AgentCaller.Valid() && c.ModeName == c.Mode() && (c.Kind == "snapshot" || c.Kind == "")
	if c.Snapshot == "" {
		valid = c.Kind == "" && c.Conversation != "" && c.ModeName != "" && c.Owner("").Principal().Valid()
	}
	return valid && c.Index >= 1 && c.Invocation != "" && c.AgentRun != "" && len(c.Invocation) <= 512 && len(c.AgentRun) <= 512 && len(c.Trace) <= 512 && !strings.ContainsAny(c.Invocation+c.AgentRun+c.Trace, "\x00\r\n")
}
func (c AgentModelCaller) Metering() map[string]string {
	meta := map[string]string{"source": "agent_llm_gateway", "agent_run_id": c.AgentRun, "invocation_id": c.Invocation, "agent_mode": c.ModeName, "app_id": c.App, "call_index": strconv.Itoa(c.Index)}
	for k, v := range map[string]string{"agent_config_version_kind": c.Kind, "workflow_run_id": c.Run, "node_execution_id": c.Execution, "trace_id": c.Trace} {
		if v != "" {
			meta[k] = v
		}
	}
	return meta
}
