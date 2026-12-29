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
	AgentPAT(context.Context, Scope) (AgentPATStatus, error)
	RotateAgentPAT(context.Context, Scope, IssueAgentPAT) (AgentPATStatus, error)
	AgentLogMessages(context.Context, Scope, LogSelection, string) (Page, bool, error)
	MarkAgentLogRead(context.Context, Scope, string) error
	AgentLogs(context.Context, Scope, LogSelection) (Page, error)
	AgentStatistics(context.Context, Scope, LogSource, StatisticRange) ([]AgentStatisticDay, error)
	AgentLogApps(context.Context, Scope) ([]LogIdentity, error)
	AgentLogCallers(context.Context, Scope, Filter) ([]LogIdentity, error)
	AgentEditor
	AgentApps(context.Context, Scope, Filter) (AgentPage, error)
	InviteAgents(context.Context, Scope, Filter) (Page, error)
	AgentReferences(context.Context, Scope, Filter, []string) (map[string]AgentReferences, error)
	AgentRuntimeApplication(ctx context.Context, tenant, agent string) (string, error)
	PrepareAgentDebug(context.Context, Scope, bool, string) (AgentDebug, error)
	UpdateAgentFeatures(context.Context, Scope, map[string]any) error
	CreateAgent(context.Context, Scope, AgentMetadata) (Scope, error)
	CopyAgent(context.Context, Scope, AgentCopy) (Scope, error)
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

type AgentReferences struct {
	Count     int64           `json:"-"`
	Tags      json.RawMessage `json:"-"`
	Calling   []View          `json:"agent_app_references"`
	Published []View          `json:"data"`
}

func (r AgentReferences) Invite(doc View) {
	doc["reference_count"], doc["tags"] = r.Count, r.Tags
	doc["published_references"], doc["published_reference_count"] = r.Published, len(r.Published)
	var nodes int
	for _, w := range r.Published {
		ids, _ := w["node_ids"].([]any)
		nodes += len(ids)
	}
	doc["published_node_reference_count"] = nodes
	existing, _ := doc["existing_node_ids"].([]any)
	doc["is_in_current_workflow"], doc["in_current_workflow_count"] = len(existing) > 0, len(existing)
}

type AgentPage struct {
	Page
	Counts struct {
		Published int64 `json:"published"`
		Drafts    int64 `json:"drafts"`
	} `json:"publication_counts"`
}

func (r AgentReferences) Summary(doc View) {
	doc["reference_count"], doc["tags"] = r.Count, r.Tags
	doc["agent_app_references"] = r.Calling
	published := make([]View, 0, len(r.Published))
	for _, ref := range r.Published {
		item := View{}
		for _, key := range []string{"app_id", "app_name", "app_icon_type", "app_icon", "app_icon_background"} {
			item[key] = ref[key]
		}
		published = append(published, item)
	}
	doc["published_reference_count"], doc["published_references"] = len(published), published
}
