package domain

import (
	"encoding/json"
	"fmt"
)

// DecodeModelColumns decodes the public fields shared by the app editor,
// exports and generation. App model configuration rows use JSON in text columns.
func DecodeModelColumns(row View, detail bool) (View, error) {
	out := View{}
	for _, key := range []string{"created_by", "created_at", "updated_by", "updated_at", "pre_prompt"} {
		out[key] = row[key]
	}
	fields := map[string]string{"model": "{}"}
	if detail {
		for _, key := range []string{"prompt_type", "opening_statement", "dataset_query_variable"} {
			out[key] = row[key]
		}
		for _, key := range []string{"suggested_questions_after_answer", "speech_to_text", "retriever_resource", "text_to_speech", "sensitive_word_avoidance", "file_upload", "agent_mode"} {
			fields[key] = `{"enabled":false}`
		}
		for _, key := range []string{"chat_prompt_config", "completion_prompt_config", "dataset_configs"} {
			fields[key] = "{}"
		}
		for _, key := range []string{"suggested_questions", "user_input_form"} {
			fields[key] = "[]"
		}
	}
	for k, d := range fields {
		v, _ := row[k].(string)
		if v == "" || v == "null" {
			v = d
		}
		var val any
		if err := json.Unmarshal([]byte(v), &val); err != nil {
			return nil, fmt.Errorf("invalid stored model field %s: %w", k, err)
		}
		out[k] = val
	}
	return out, nil
}
