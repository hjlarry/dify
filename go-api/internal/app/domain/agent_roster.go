package domain

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Roster interface {
	CreateAgent(context.Context, Scope, AgentMetadata) (Scope, error)
	AgentBuild(context.Context, Scope) (AgentBuild, error)
}

type AgentMetadata struct {
	Metadata
	Role *string `json:"role"`
}

func (m AgentMetadata) Validate() error {
	if m.Role != nil && utf8.RuneCountInString(*m.Role) > 255 {
		return ErrInvalid
	}
	return m.Metadata.Validate(false)
}
func (m AgentMetadata) AgentRole() string {
	if m.Role == nil {
		return ""
	}
	return strings.TrimSpace(*m.Role)
}

type AgentBuild struct {
	AppID, Role, Conversation string
	Messages                  int64
	Ready                     bool
}

// Derived from the 1.21.1 AgentSoulConfig defaults, including file upload
// settings and empty collection shapes expected by the existing editor.
//
//go:embed agent_soul.json
var initialAgentConfig []byte

func InitialAgentSoul(providerName, modelName string) (string, bool, error) {
	id, err := provider.ParseID(providerName)
	if err != nil || modelName == "" {
		return string(initialAgentConfig), false, nil
	}
	var config View
	if err = json.Unmarshal(initialAgentConfig, &config); err != nil {
		return "", false, err
	}
	config["model"] = View{
		"plugin_id": id.Plugin, "model_provider": id.String(), "model": modelName, "credential_ref": nil,
		"model_settings": View{"temperature": nil, "top_p": nil, "presence_penalty": nil, "frequency_penalty": nil, "max_tokens": nil, "stop": nil, "response_format": nil},
	}
	raw, err := json.Marshal(config)
	return string(raw), true, err
}
