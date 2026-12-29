package domain

import (
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var ErrConfig = errors.New("App unavailable, please check your app configurations.")

type DirectConfig struct {
	Model struct {
		Provider, Name, Mode string
		Parameters           engine.Fields `json:"completion_params"`
	}
	Opening      string          `json:"opening_statement"`
	Instructions string          `json:"pre_prompt"`
	Form         json.RawMessage `json:"user_input_form"`
	PromptType   string          `json:"prompt_type"`
	Chat         struct {
		Prompt []struct{ Role, Text string }
	} `json:"chat_prompt_config"`
	Completion struct {
		Prompt struct{ Text string }
		Prefix struct {
			User      string `json:"user_prefix"`
			Assistant string `json:"assistant_prefix"`
		} `json:"conversation_histories_role"`
	} `json:"completion_prompt_config"`
	Upload struct {
		Enabled bool
		Image   struct {
			Enabled bool
			Detail  string
		}
	} `json:"file_upload"`
	Sources      struct{ Enabled bool } `json:"retriever_resource"`
	DatasetQuery string                 `json:"dataset_query_variable"`
	Datasets     json.RawMessage        `json:"dataset_configs"`
	Agent        json.RawMessage        `json:"agent_mode"`
	Moderation   json.RawMessage        `json:"sensitive_word_avoidance"`
}

type Direct struct {
	Turn
	Config     DirectConfig
	Values     engine.Fields
	InputOrder []string
	Target     provider.Target
	Parameters engine.Fields
	Stop       []string
}

func (d *Direct) Configure(raw []byte) error {
	c := &d.Config
	if !json.Valid(raw) || json.Unmarshal(raw, c) != nil {
		return ErrConfig
	}
	if c.PromptType == "" {
		c.PromptType = "simple"
	}
	if c.PromptType != "simple" && c.PromptType != "advanced" || c.Model.Mode != "" && c.Model.Mode != "chat" && c.Model.Mode != "completion" {
		return ErrConfig
	}
	id, err := provider.ParseID(c.Model.Provider)
	if err != nil {
		return ErrConfig
	}
	d.Target = provider.Target{Provider: id, Model: c.Model.Name, Type: "llm"}
	if !d.Target.Valid() || c.Model.Name == "" {
		return ErrConfig
	}
	d.Parameters = engine.Fields{}
	for k, val := range c.Model.Parameters {
		if k == "stop" {
			if val != nil {
				b, err := json.Marshal(val)
				if err != nil || json.Unmarshal(b, &d.Stop) != nil {
					return ErrConfig
				}
			}
			continue
		}
		d.Parameters[k] = val
	}
	d.Provider, d.Model = c.Model.Provider, c.Model.Name
	return nil
}

var placeholder = regexp.MustCompile(`\{\{([a-zA-Z_][a-zA-Z0-9_]{0,29}|#histories#|#query#|#context#)\}\}`)
var modelMarker = regexp.MustCompile(`<\|.*?\|>`)

// Prompt expands the authored template once. Nested placeholders in a user
// value lose one pair of braces and cannot introduce new model instructions.
func Prompt(template string, inputs engine.Fields) string {
	s := placeholder.ReplaceAllStringFunc(template, func(match string) string {
		value, ok := inputs[match[2:len(match)-2]]
		if !ok {
			return match[1 : len(match)-1]
		}
		if value == nil {
			return ""
		}
		v, err := engine.NewValue(value)
		if err != nil {
			return ""
		}
		return placeholder.ReplaceAllString(v.Diagnostic(), "{${1}}")
	})
	return strings.ReplaceAll(modelMarker.ReplaceAllString(s, ""), "\x00", "")
}

// DirectResult contains the persistable subset of a provider response.
// Prompt entries hold text and attachment references, never encoded content.
type DirectResult struct {
	Launch          *run.CallLaunch  `json:"-"`
	Agent           *AgentSettlement `json:"-"`
	Answer, Failure string
	Prompts         []engine.Fields
	Usage           provider.Usage
	Sources         []engine.Fields
	Metadata        engine.Fields
}

func (r DirectResult) Reply(t Turn) (run.Reply, error) {
	m := run.Reply{ID: t.Message, Conversation: t.Conversation, Answer: strings.ReplaceAll(r.Answer, "\x00", ""), Created: t.Created, Status: "normal", Error: r.Failure}
	if r.Failure != "" {
		m.Status = "error"
	}
	meta := maps.Clone(r.Metadata)
	if meta == nil {
		meta = engine.Fields{}
	}
	meta["usage"] = r.Usage
	if len(r.Sources) > 0 {
		meta["retriever_resources"] = r.Sources
	}
	raw, err := json.Marshal(meta)
	m.Metadata = raw
	return m, err
}
