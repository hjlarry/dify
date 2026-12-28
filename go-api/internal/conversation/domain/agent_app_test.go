package domain

import (
	"encoding/json"
	"testing"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentSnapshotFeatures(t *testing.T) {
	soul, err := run.ParseAgentSoul(`{"model":{"plugin_id":"langgenius/demo","model_provider":"langgenius/demo/demo","model":"test-chat","model_settings":{"temperature":0.1}},"prompt":{"system_prompt":"system"},"app_variables":[{"type":" BOOL ","name":"enabled","default":false},{"type":"long_text","name":"body","required":true},{"type":"float","name":"size","default":1.2},{"type":"other","name":"extra"}],"app_features":{"opening_statement":null,"suggested_questions":["问"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"opening_statement":"欢迎","file_upload":{"enabled":false},"model":{"name":"wrong"},"user_input_form":[{"text-input":{"variable":"private"}}]}`)
	data, err := AgentFeatures(soul, legacy)
	var d Direct
	if err != nil || d.Configure(data) != nil || d.Model != "test-chat" || d.Parameters["temperature"] != 0.1 || d.Config.Instructions != "system" || d.Config.Opening != "欢迎" || !d.Config.Upload.Enabled {
		t.Fatal(string(data), err)
	}
	var config struct {
		Form []map[string]map[string]any `json:"user_input_form"`
	}
	if json.Unmarshal(data, &config) != nil || len(config.Form) != 4 || config.Form[0]["checkbox"]["default"] != false || config.Form[1]["paragraph"]["required"] != true || config.Form[2]["number"]["default"] != 1.2 || config.Form[3]["text-input"]["variable"] != "extra" {
		t.Fatal(string(data))
	}
	soul.AppFeatures["file_upload"] = map[string]any{"enabled": false}
	soul.AppFeatures["opening_statement"] = "Hello"
	data, err = AgentFeatures(soul, legacy)
	d = Direct{}
	if err != nil || d.Configure(data) != nil || d.Config.Upload.Enabled || d.Config.Opening != "Hello" {
		t.Fatal(string(data), err)
	}
}
