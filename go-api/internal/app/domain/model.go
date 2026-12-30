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
		for _, key := range []string{"suggested_questions_after_answer", "speech_to_text", "text_to_speech"} {
			fields[key] = `{"enabled":false}`
		}
		// AppModelConfig exposes different defaults for an absent dataset
		// configuration and a populated, pre-retrieval_model configuration.
		fields["retriever_resource"] = `{"enabled":true}`
		fields["sensitive_word_avoidance"] = `{"enabled":false,"type":"","config":{}}`
		fields["agent_mode"] = `{"enabled":false,"strategy":null,"tools":[],"prompt":null}`
		fields["file_upload"] = `{"image":{"enabled":false,"number_limits":3,"detail":"high","transfer_methods":["remote_url","local_file"]}}`
		fields["dataset_configs"] = `{"retrieval_model":"multiple"}`
		for _, key := range []string{"chat_prompt_config", "completion_prompt_config"} {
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
		if config := obj(val); k == "dataset_configs" && config != nil {
			if _, ok := config["retrieval_model"]; !ok {
				config["retrieval_model"] = "single"
			}
		}
		out[k] = val
	}
	return out, nil
}

// StorageFields mirrors AppModelConfig._dump_optional. Empty settings are
// SQL NULL on disk, while an explicit {"enabled":false} must survive.
func (c ClassicModel) StorageFields() map[string]any {
	out := make(map[string]any, len(c))
	for key, v := range c {
		switch field := v.(type) {
		case map[string]any:
			if len(field) == 0 {
				continue
			}
		case []any:
			if len(field) == 0 {
				continue
			}
		}
		out[key] = v
	}
	return out
}
