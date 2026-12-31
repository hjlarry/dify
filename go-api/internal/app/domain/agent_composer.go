package domain

import (
	_ "embed"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// ComposerSavePayload from Dify 1.21.1. Includes factory defaults for empty
// collections and nested models, with descriptions and titles omitted.
//
//go:embed composer_schema.json
var composerSchema []byte

var composerValidator = sync.OnceValue(func() *jsonschema.Schema { return compileNodeValidator(composerSchema).schema })

var (
	ErrSoulLocked       = identity.Reject(400, "agent_soul_locked_error", "Agent Soul is locked for this workflow node.")
	ErrUnavailableSpace = ComposerError("knowledge_fs_space_unavailable: one or more selected Agent Knowledge Bases are unavailable or unauthorized")
	ErrToolApplication  = ComposerError("Selected tool app is unavailable in this workspace.")
)

// Dify clients distinguish rejected configurations from request parameter errors.
func ComposerError(reason string) error {
	return identity.Reject(400, "invalid_composer_config_error", reason)
}

func ComposerParameterError(reason string) error {
	return identity.Reject(400, "invalid_param", reason)
}

// Use defaults only after validation. No request can mutate the compiled
// schema. Records with unspecified extra handling ignore unknown fields,
// while flexible configs keep their extensions.
func composerDefaults(schema *jsonschema.Schema, value any) {
	if value == nil || schema == nil {
		return
	}
	if schema.Ref != nil {
		composerDefaults(schema.Ref, value)
		return
	}
	for _, opt := range schema.AnyOf {
		if opt.Ref != nil && opt.Validate(value) == nil {
			composerDefaults(opt, value)
			return
		}
	}
	switch v := value.(type) {
	case map[string]any:
		if len(schema.Properties) == 0 {
			return
		}
		if schema.AdditionalProperties == nil {
			for k := range v {
				if schema.Properties[k] == nil {
					delete(v, k)
				}
			}
		}
		for key, sub := range schema.Properties {
			if _, ok := v[key]; !ok && sub.Default != nil {
				switch x := (*sub.Default).(type) {
				case map[string]any:
					v[key] = maps.Clone(x)
				case []any:
					v[key] = slices.Clone(x)
				default:
					v[key] = x
				}
			}
			composerDefaults(sub, v[key])
		}
	case []any:
		for _, item := range v {
			composerDefaults(schema.Items2020, item)
		}
	}
}

type AgentComposer struct {
	Input                      map[string]any
	Soul                       map[string]any
	Config                     run.AgentSoul
	Supplied                   map[string]bool
	RequestedSession           *bool
	ToolApps, Spaces, Datasets []string
}

func entries(v any) []any { items, _ := v.([]any); return items }

// ParseAgentComposer takes ownership of one decoded Console payload. Validate
// without minting CLI IDs on dry runs, so validation has no side effects.
func ParseAgentComposer(input map[string]any, save bool) (AgentComposer, error) {
	c := AgentComposer{Input: input, Soul: obj(input["agent_soul"]), Supplied: map[string]bool{}}
	if enabled, ok := obj(input["node_job"])["continue_agent_session"].(bool); ok {
		c.RequestedSession = &enabled
	}
	for key := range c.Soul {
		c.Supplied[key] = true
	}
	if err := c.normalizeLegacy(); err != nil {
		return c, err
	}
	schema := composerValidator()
	if !normalizeNodeJob(obj(input["node_job"])) || schema.Validate(input) != nil {
		return c, ErrInvalid
	}
	composerDefaults(schema, input)
	if c.Soul == nil {
		return c, nil
	}
	if input["variant"] == "workflow" && obj(input["soul_lock"])["locked"] == true && input["save_strategy"] != "node_job_only" {
		return c, ErrSoulLocked
	}
	if err := c.validateTools(save); err != nil {
		return c, err
	}
	if err := c.normalizeKnowledge(); err != nil {
		return c, err
	}
	seen := map[string]bool{}
	for _, raw := range entries(c.Soul["call_agents"]) {
		ref := obj(raw)
		id, err := uuid.Parse(text(ref["agent_id"]))
		if err != nil || seen[id.String()] {
			return c, ErrInvalid
		}
		ref["agent_id"] = id.String()
		seen[id.String()] = true
	}
	data, err := json.Marshal(c.Soul)
	if err != nil {
		return c, ErrInvalid
	}
	c.Config, err = run.DecodeAgentConfig(string(data))
	if err != nil {
		return c, ErrInvalid
	}
	return c, nil
}

func (c *AgentComposer) normalizeLegacy() error {
	for _, raw := range entries(obj(c.Soul["knowledge"])["sets"]) {
		run.NormalizeAgentFilter(obj(raw))
	}
	for _, key := range []string{"app_features", "misc_legacy"} {
		for _, name := range []string{"text_to_speech", "speech_to_text"} {
			toggle := obj(obj(c.Soul[key])[name])
			if v, ok := toggle["enabled"]; ok {
				if _, ok := v.(bool); !ok {
					toggle["enabled"] = false
				}
			}
		}
	}
	for _, key := range []string{"config_files", "config_skills"} {
		for _, raw := range entries(c.Soul[key]) {
			asset := obj(raw)
			if asset["is_missing"] == true && asset["file_id"] == nil {
				asset["file_id"] = ""
			}
			if name, ok := asset["name"].(string); ok {
				asset["name"] = strings.TrimSpace(name)
			}
		}
	}
	for _, raw := range entries(obj(c.Soul["tools"])["dify_tools"]) {
		tool := obj(raw)
		if tool == nil {
			return ErrInvalid
		}
		if val := text(tool["provider_name"]); tool["provider_id"] == nil && val != "" {
			tool["provider_id"] = val
		}
		if params := obj(tool["tool_parameters"]); tool["runtime_parameters"] == nil && params != nil {
			tool["runtime_parameters"] = params
		}
		if id := text(tool["credential_id"]); tool["credential_ref"] == nil && id != "" {
			provider := text(tool["provider_id"])
			if provider == "" {
				provider = text(tool["provider"])
			}
			tool["credential_ref"] = map[string]any{"type": "tool", "id": id, "provider": provider}
		}
		for _, param := range obj(tool["runtime_parameters"]) {
			if selector := obj(param); selector != nil {
				if !safeSelector(selector) {
					return ErrInvalid
				}
				_, app := selector["app_id"]
				if app && selector["type"] == "app-selector" || !app && selector["type"] == "model-selector" {
					delete(selector, "type")
				}
			}
		}
	}
	return nil
}

func (c AgentComposer) MergeDraft(raw string, personal bool) (string, error) {
	if c.Soul == nil {
		return "", ComposerError("agent_soul is required")
	}
	var prev map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&prev) != nil || prev == nil {
		return "", ErrInvalid
	}
	next := maps.Clone(c.Soul)
	if !c.Supplied["config_files"] && prev["config_files"] != nil {
		next["config_files"] = prev["config_files"]
	}
	if personal {
		old, err := run.DecodeAgentConfig(raw)
		if err != nil {
			return "", ErrInvalid
		}
		if c.Supplied["call_agents"] && !(len(old.Calls) == 0 && len(c.Config.Calls) == 0) && !reflect.DeepEqual(old.Calls, c.Config.Calls) ||
			c.Supplied["allow_temporary_agents"] && old.Temporary != c.Config.Temporary ||
			c.Supplied["prompt"] && !slices.Equal(run.AgentMentionTokens(old.Prompt.System), run.AgentMentionTokens(c.Config.Prompt.System)) {
			return "", ComposerError("Builder cannot edit Call agent configuration or references.")
		}
		for _, key := range []string{"call_agents", "allow_temporary_agents", "prompt"} {
			if (key != "prompt" || !c.Supplied["prompt"]) && prev[key] != nil {
				next[key] = prev[key]
			}
		}
	}
	data, err := json.Marshal(next)
	return string(data), err
}
