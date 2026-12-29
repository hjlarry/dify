package domain

import "github.com/langgenius/dify/go-api/internal/workflow/engine"

// ChildAccess contains server-resolved state only. It must not be
// serialized into callback responses or passed to model providers.
type ChildAccess struct {
	Work        CallWork         `json:"-"`
	Plan        *TemporaryConfig `json:"-"`
	Soul        AgentSoul        `json:"-"`
	Files       []engine.File    `json:"-"`
	Scope       AgentScope       `json:"-"`
	Participant string           `json:"-"`
}
