package domain

import (
	"errors"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var ErrAgentNotPublished = errors.New("Agent has not been published. Please publish the Agent before using the API.")

type AgentVersion struct {
	Agent, Snapshot, Home, Config string `json:"-"`
}

func (v AgentVersion) Scope(t Turn) run.AgentScope {
	return run.AgentScope{Owner: t.Owner(), Message: t.Message, Task: t.Task, AppAgent: v.Agent, AppVersion: v.Snapshot}
}
