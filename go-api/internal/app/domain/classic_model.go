package domain

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// AppModelConfigPayload.model_json_schema() from Dify 1.21.1, limited to
// retained fields. Arbitrary JSON values are already typed by the decoder.
//
//go:embed classic_model_schema.json
var classicSchema []byte
var classicValidator = sync.OnceValue(func() nodeValidator { return compileNodeValidator(classicSchema) })

type ClassicModel map[string]any

// ParseClassicModel takes ownership of a Console form. Only the supported
// top-level settings are allowed to survive into a stored revision.
func ParseClassicModel(body map[string]any) (ClassicModel, error) {
	schema := classicValidator().schema
	coerceClassic(schema, body)
	if body == nil || schema.Validate(body) != nil {
		return nil, ErrInvalid
	}
	for key := range body {
		if schema.Properties[key] == nil {
			delete(body, key)
		}
	}
	return ClassicModel(body), nil
}

func (c ClassicModel) Selection() (provider, name string) {
	m := obj(c["model"])
	return text(m["provider"]), text(m["name"])
}

// Normalize applies provider facts before validating the chosen prompt style.
func (c ClassicModel) Normalize(mode, provider, modelMode string) error {
	if mode != "chat" && mode != "agent-chat" {
		return ErrConsoleApp
	}
	model := obj(c["model"])
	params := obj(model["completion_params"])
	if params == nil {
		return Invalid("model.completion_params must be of object type")
	}
	model["provider"], model["mode"] = provider, modelMode
	if _, ok := params["stop"]; !ok {
		params["stop"] = []any{}
	}
	stops, ok := params["stop"].([]any)
	if !ok {
		return Invalid("stop in model.completion_params must be of list type")
	}
	if len(stops) > 4 {
		return Invalid("stop sequences must be less than 4")
	}
	for _, key := range []string{"chat_prompt_config", "completion_prompt_config", "agent_mode", "file_upload", "dataset_configs", "retriever_resource", "suggested_questions_after_answer", "sensitive_word_avoidance"} {
		if c[key] == nil {
			c[key] = map[string]any{}
		}
	}
	for _, key := range []string{"user_input_form", "suggested_questions"} {
		if c[key] == nil {
			c[key] = []any{}
		}
	}
	for _, key := range []string{"retriever_resource", "suggested_questions_after_answer", "sensitive_word_avoidance", "agent_mode"} {
		field := obj(c[key])
		if field["enabled"] == nil {
			field["enabled"] = false
		}
	}
	c["opening_statement"] = text(c["opening_statement"])
	if _, ok := c["dataset_query_variable"]; !ok {
		c["dataset_query_variable"] = nil
	}
	if err := c.validateInputs(); err != nil {
		return err
	}
	if err := c.validatePrompts(mode, modelMode); err != nil {
		return err
	}
	if err := c.normalizeAgent(mode); err != nil {
		return err
	}
	if utf8.RuneCountInString(text(obj(c["suggested_questions_after_answer"])["prompt"])) > 1000 {
		return Invalid("prompt in suggested_questions_after_answer must be less than or equal to 1000 characters")
	}
	return normalizeModeration(c)
}

func (c ClassicModel) validatePrompts(mode, modelMode string) error {
	if c["prompt_type"] != "advanced" {
		c["prompt_type"] = "simple"
		c["pre_prompt"] = text(c["pre_prompt"])
		return nil
	}
	if _, ok := c["pre_prompt"]; !ok {
		c["pre_prompt"] = nil
	}
	chat, completion := obj(c["chat_prompt_config"]), obj(c["completion_prompt_config"])
	if len(chat) == 0 && len(completion) == 0 {
		return Invalid("chat_prompt_config or completion_prompt_config is required when prompt_type is advanced")
	}
	if modelMode == "chat" {
		if chat["prompt"] == nil {
			return Invalid("chat_prompt_config.prompt is required")
		}
		if len(entries(chat["prompt"])) > 10 {
			return Invalid("prompt messages must be less than 10")
		}
	} else if modelMode == "completion" && mode == "chat" {
		roles := obj(completion["conversation_histories_role"])
		if roles == nil {
			return Invalid("completion_prompt_config.conversation_histories_role is required")
		}
		if roles["user_prefix"] == "" {
			roles["user_prefix"] = "Human"
		}
		if roles["assistant_prefix"] == "" {
			roles["assistant_prefix"] = "Assistant"
		}
	}
	return nil
}

var classicInputName = regexp.MustCompile(`^[\x{4e00}-\x{9fa5}A-Za-z0-9_\x{1F300}-\x{1F64F}\x{1F680}-\x{1F6FF}]{1,100}$`)

func (c ClassicModel) validateInputs() error {
	for _, raw := range entries(c["user_input_form"]) {
		for kind, value := range obj(raw) {
			field := obj(value)
			name := text(field["variable"])
			if !classicInputName.MatchString(name) || name[0] >= '0' && name[0] <= '9' {
				return Invalid("variable in user_input_form must be a string, and cannot start with a number")
			}
			if field["required"] == nil {
				field["required"] = false
			}
			if kind == "select" {
				if field["options"] == nil {
					field["options"] = []any{}
				}
				if d := field["default"]; hasSelectDefault(d) && !slices.Contains(entries(field["options"]), d) {
					return Invalid("default value in user_input_form must be in the options list")
				}
			}
		}
	}
	return nil
}

func (c ClassicModel) normalizeAgent(mode string) error {
	agent := obj(c["agent_mode"])
	strategy := text(agent["strategy"])
	if strategy == "" {
		strategy = "router"
		agent["strategy"] = strategy
	}
	if mode == "agent-chat" && !slices.Contains([]string{"router", "react_router", "react", "function_call"}, strategy) {
		return Invalid("strategy in agent_mode must be in the specified strategy list")
	}
	if agent["tools"] == nil {
		agent["tools"] = []any{}
	}
	for _, value := range entries(agent["tools"]) {
		tool := obj(value)
		if tool["provider_type"] == nil {
			for _, key := range []string{"dataset", "google_search", "web_reader", "wikipedia", "current_datetime", "sensitive-word-avoidance"} {
				if item := obj(tool[key]); item != nil {
					tool = item
					if key == "dataset" && (mode == "agent-chat" || strategy == "router" || strategy == "react_router") {
						if _, ok := item["id"]; !ok {
							return Invalid("id is required in dataset")
						}
						if uuid.Validate(text(item["id"])) != nil {
							return Invalid("id in dataset must be of UUID type")
						}
					}
					break
				}
			}
		}
		if tool["enabled"] == nil {
			tool["enabled"] = false
		}
	}
	datasets := obj(c["dataset_configs"])
	if _, ok := datasets["retrieval_model"]; !ok {
		datasets["retrieval_model"] = "single"
	}
	if len(obj(datasets["datasets"])) == 0 {
		datasets["datasets"] = map[string]any{"strategy": "router", "datasets": []any{}}
	}
	return nil
}

// Only declared numeric and boolean form fields use lax parsing. In
// particular completion parameters, tools' JSON inputs and defaults are opaque.
func coerceClassic(s *jsonschema.Schema, v any) any {
	if s == nil || v == nil {
		return v
	}
	if s.Ref != nil {
		return coerceClassic(s.Ref, v)
	}
	for _, branch := range s.AnyOf {
		v = coerceClassic(branch, v)
	}
	switch raw := v.(type) {
	case map[string]any:
		for key, sub := range s.Properties {
			if val, ok := raw[key]; ok {
				raw[key] = coerceClassic(sub, val)
			}
		}
	case []any:
		if s.Items2020 != nil {
			for i, item := range raw {
				raw[i] = coerceClassic(s.Items2020, item)
			}
		}
	default:
		if s.Types == nil {
			return v
		}
		return coerceClassicScalar(v, s.Types.ToStrings()...)
	}
	return v
}

func coerceClassicScalar(v any, kinds ...string) any {
	switch {
	case slices.Contains(kinds, "boolean"):
		switch p := v.(type) {
		case string:
			switch strings.ToLower(p) {
			case "true", "t", "on", "y", "yes", "1":
				return true
			case "false", "f", "off", "n", "no", "0":
				return false
			}
		case json.Number:
			if n, err := p.Float64(); err == nil && (n == 0 || n == 1) {
				return n == 1
			}
		case float64:
			if p == 0 || p == 1 {
				return p == 1
			}
		}
	case slices.Contains(kinds, "integer") || slices.Contains(kinds, "number"):
		switch p := v.(type) {
		case bool:
			if p {
				return 1
			}
			return 0
		case string:
			val := strings.TrimSpace(p)
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				return n
			}
			if slices.Contains(kinds, "number") {
				if n, err := strconv.ParseFloat(val, 64); err == nil && json.Valid([]byte(val)) {
					return n
				}
			}
		}
	}
	return v
}

func hasSelectDefault(v any) bool {
	switch d := v.(type) {
	case []any:
		return len(d) > 0
	case map[string]any:
		return len(d) > 0
	case json.Number:
		n, _ := d.Float64()
		return n != 0
	case float64:
		return d != 0
	}
	return v != nil && v != "" && v != false
}

type ClassicRevision struct {
	ID, Mode string
	Agent    map[string]any
}

func (r ClassicRevision) PromotesAgent() bool {
	strategy := text(r.Agent["strategy"])
	return r.Mode == "chat" && r.Agent["enabled"] == true && (strategy == "function_call" || strategy == "react")
}

// A legacy router validates dataset tools. The modern retrieval form
// keeps absent dataset references editable but can only join local rows.
func (c ClassicModel) DatasetReferences(mode string) (ids, required []string) {
	agent := obj(c["agent_mode"])
	strategy := text(agent["strategy"])
	collect := func(items []any, strict bool) {
		for _, item := range items {
			data := obj(item)
			if len(data) != 1 {
				continue
			}
			id, err := uuid.Parse(text(obj(data["dataset"])["id"]))
			if err != nil {
				continue
			}
			ids = append(ids, id.String())
			if strict {
				required = append(required, id.String())
			}
		}
	}
	collect(entries(agent["tools"]), mode == "agent-chat" || strategy == "router" || strategy == "react_router")
	collect(entries(obj(obj(c["dataset_configs"])["datasets"])["datasets"]), false)
	return ids, required
}
