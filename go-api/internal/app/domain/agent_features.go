package domain

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/moderation"
)

// AgentFeatures is the runtime app's full settings form. A save creates a
// fresh app_model_configs row. Composer-only settings stay on the Agent.
func AgentFeatures(body map[string]any) (map[string]any, error) {
	if body == nil {
		return nil, ErrInvalid
	}
	fields := map[string]any{
		"opening_statement": "", "suggested_questions": []any{},
		"retriever_resource":               map[string]any{"enabled": false},
		"suggested_questions_after_answer": map[string]any{"enabled": false},
		"sensitive_word_avoidance":         map[string]any{"enabled": false},
	}
	for key := range fields {
		if input := body[key]; input != nil {
			fields[key] = input
		}
	}
	soul := map[string]any{"app_features": fields}
	schema := composerValidator().Properties["agent_soul"]
	if schema.Validate(soul) != nil {
		return nil, ErrInvalid
	}
	// Apply the toggle defaults from the same schema used by the composer
	// without introducing its file upload or model configuration.
	for _, key := range []string{"retriever_resource", "suggested_questions_after_answer", "sensitive_word_avoidance"} {
		feature := obj(fields[key])
		if _, ok := feature["enabled"]; !ok {
			feature["enabled"] = false
		}
	}
	follow := obj(fields["suggested_questions_after_answer"])
	if utf8.RuneCountInString(text(follow["prompt"])) > 1000 {
		return nil, ErrInvalid
	}
	for _, key := range []string{"model", "prompt"} {
		if follow[key] == nil {
			delete(follow, key)
		}
	}
	if model := obj(follow["model"]); model != nil {
		for _, key := range []string{"mode", "completion_params"} {
			if model[key] == nil {
				delete(model, key)
			}
		}
	}
	return fields, normalizeModeration(fields)
}

func normalizeModeration(fields map[string]any) error {
	rule := obj(fields["sensitive_word_avoidance"])
	if rule["enabled"] == false {
		fields["sensitive_word_avoidance"] = map[string]any{"enabled": false}
	} else {
		cfg := obj(rule["config"])
		for _, key := range []string{"inputs_config", "outputs_config"} {
			phase := obj(cfg[key])
			if phase != nil && phase["enabled"] == nil {
				phase["enabled"] = false
			}
		}
		raw, err := json.Marshal(rule)
		if err != nil || moderation.Validate(raw) != nil {
			return ErrInvalid
		}
	}
	return nil
}
