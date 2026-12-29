package domain

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentConfigEdit struct {
	EnvText *string `json:"env_text"`
	Prompt  *string `json:"prompt"`
	Note    *string `json:"note"`
}

var agentReference = regexp.MustCompile(`\[\x{a7}agent:[^\x{a7}]*\x{a7}\]`)

func AgentReferences(text string) []string {
	refs := agentReference.FindAllString(text, -1)
	return slices.DeleteFunc(refs, func(ref string) bool {
		label, ok := strings.CutSuffix(strings.TrimPrefix(ref, "[\u00a7agent:"), ":output\u00a7]")
		return ok && !strings.Contains(label, ":") && utf8.RuneCountInString(label) <= 255 && uuid.Validate(label) != nil
	})
}

func (e AgentConfigEdit) Apply(raw string) (string, run.AgentSoul, error) {
	soul, err := run.DecodeAgentConfig(raw)
	if err != nil {
		return "", soul, err
	}
	// Keep fields the execution projection does not use, including disabled tools,
	// model provider metadata and integer IDs outside the float64 range.
	var config map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&config) != nil || config == nil {
		return "", soul, ErrInvalid
	}
	if e.Prompt != nil {
		if !slices.Equal(AgentReferences(*e.Prompt), AgentReferences(soul.Prompt.System)) {
			return "", soul, identity.Reject(400, "builder_delegation_read_only", "Builder cannot edit Call agent references.")
		}
		prompt, _ := config["prompt"].(map[string]any)
		if prompt == nil {
			prompt = map[string]any{}
			config["prompt"] = prompt
		}
		prompt["system_prompt"] = *e.Prompt
	}
	if e.Note != nil {
		config["config_note"] = *e.Note
	}
	if e.EnvText != nil {
		vars, err := applyEnv(soul.Env.Variables, *e.EnvText)
		if err != nil {
			return "", soul, err
		}
		env, _ := config["env"].(map[string]any)
		if env == nil {
			env = map[string]any{}
			config["env"] = env
		}
		env["variables"] = vars
	}
	b, err := json.Marshal(config)
	if err != nil {
		return "", soul, err
	}
	soul, err = run.DecodeAgentConfig(string(b))
	return string(b), soul, err
}
