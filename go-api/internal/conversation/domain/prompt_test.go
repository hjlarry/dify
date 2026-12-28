package domain

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

const promptConfig = `{
 "model":{"name":"test-chat","mode":"chat","provider":"langgenius/demo/demo","completion_params":{"stop":["END"]}},
 "pre_prompt":"请称呼我 {{name}}",
 "chat_prompt_config":{"prompt":[{"text":"您好 {{name}} {{#query#}}","role":"system"},{"role":"user","text":"补充"}]},
 "completion_prompt_config":{"prompt":{"text":"您好 {{name}} {{#query#}}"}}
}`

// Captured from 1.21.1 SimplePromptTransform and AdvancedPromptTransform
// with the templates above, empty files and no knowledge or memory.
func TestLegacyPrompts(t *testing.T) {
	raw, err := os.ReadFile("testdata/legacy-prompts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		App, Query, Mode string
		Template         string `json:"prompt_type"`
		Messages         []provider.Object
		Stop             []string
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 8 {
		t.Fatal(err, len(cases))
	}
	for _, tt := range cases {
		t.Run(tt.App+"/"+tt.Mode+"/"+tt.Template, func(t *testing.T) {
			d := Direct{Values: provider.Object{"name": "小王"}}
			d.Mode, d.Query = tt.App, tt.Query
			if err := d.Configure([]byte(promptConfig)); err != nil {
				t.Fatal(err)
			}
			d.Config.PromptType = tt.Template
			req, err := d.Compose(tt.Mode, nil, nil)
			if err != nil || !reflect.DeepEqual(req.Messages, tt.Messages) || !reflect.DeepEqual(req.Stop, tt.Stop) {
				t.Fatal(err, req.Messages, req.Stop)
			}
		})
	}
}

func TestLegacyHistoryAndContext(t *testing.T) {
	d := Direct{Values: provider.Object{"name": "小王", "private": "secret"}}
	d.Mode, d.Query = "chat", "你好"
	if err := d.Configure([]byte(promptConfig)); err != nil {
		t.Fatal(err)
	}
	ctx := "文档{{private}}"
	history := []provider.Object{{"role": "user", "content": "甲"}, {"role": "assistant", "content": "乙"}}
	req, err := d.Compose("chat", &ctx, history)
	if err != nil || len(req.Messages) != 4 || req.Messages[1]["content"] != "甲" || req.Messages[3]["content"] != "你好" {
		t.Fatal(req.Messages, err)
	}
	req, err = d.Compose("completion", &ctx, history)
	if err != nil || len(req.Messages) != 1 {
		t.Fatal(req.Messages, err)
	}
	content := req.Messages[0]["content"].(string)
	if !strings.Contains(content, "<context>\n文档{private}\n</context>") || !strings.Contains(content, "<histories>\nHuman: 甲\nAssistant: 乙\n</histories>") || strings.Contains(content, "secret") {
		t.Fatal(content)
	}
	d.Config.PromptType = "advanced"
	d.Config.Completion.Prefix.User, d.Config.Completion.Prefix.Assistant = "你", "我"
	d.Config.Completion.Prompt.Text = "{{#histories#}}/{{#context#}}/{{#query#}}"
	req, err = d.Compose("completion", &ctx, history)
	if err != nil || req.Messages[0]["content"] != "你: 甲\n我: 乙/文档{private}/你好" {
		t.Fatal(req.Messages, err)
	}
}
