package nodes_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

const classifierConfig = `{"type":"question-classifier","model":{"provider":"openai","name":"chat","mode":"chat"},"query_variable_selector":["s","query"],"instruction":"choose {{#s.scope#}}","classes":[{"id":"a","name":"default"},{"id":"b","name":"{{#s.scope#}} support","label":"Help"}]}`
const parameterConfig = `{"type":"parameter-extractor","model":{"provider":"openai","name":"chat","mode":"chat"},"query":["s","query"],"instruction":"only extract {{#s.scope#}}","parameters":[{"name":"flag","type":"bool","required":true},{"name":"score","type":"number","required":true},{"name":"color","type":"select","options":["blue","red"]},{"name":"tags","type":"array[string]"},{"name":"nums","type":"array[number]"},{"name":"entries","type":"array[object]"},{"name":"flags","type":"array[boolean]"}]}`
const answerJSON = `{"flag":true,"score":9,"color":"blue","tags":["a"],"nums":[1,2.5,true],"entries":[{"id":42}],"flags":[]}`

func TestClassifierAndParameterExtraction(t *testing.T) {
	pool := engine.NewPool()
	for k, v := range map[string]string{"scope": "account", "query": "How to sign in?"} {
		if err := pool.Set(engine.Selector{"s", k}, v); err != nil {
			t.Fatal(err)
		}
	}
	noText := func(engine.Chunk) error { t.Fatal("specialized node emitted raw model output"); return nil }
	for _, tc := range []struct{ text, id, name, label, kind string }{
		{"<think>{}</think>```json\n{\"category_id\":\"b\",\"category_name\":\"invented\"}\n```", "b", "account support", "Help", ""},
		{`{"category_id":"absent","category_name":"invented"}`, "a", "default", "CLASS 1", ""},
		{`{"category_id":"b"}`, "a", "default", "CLASS 1", ""},
		{"not JSON", "", "", "", "ValueError"}, {`{bad json}`, "", "", "", "OutputParserError"},
	} {
		m := modelFixture{chunks: []provider.Chunk{modelDelta(tc.text, 7)}}
		out, err := nodes.QuestionClassifier(m.runtime())(t.Context(), invocation(t, classifierConfig, pool), noText)
		if len(m.calls) != 1 || len(m.calls[0].Messages) != 6 || out.Inputs["query"] != "How to sign in?" || out.Usage.Total != 7 || !strings.Contains(m.calls[0].Messages[5]["content"].(string), `{"category_id": "b", "category_name": "account support"}`) {
			t.Fatal(out, err)
		}
		if tc.kind != "" {
			var ne *engine.NodeError
			if !errors.As(err, &ne) || ne.Type != tc.kind || out.Handle != "" {
				t.Fatal(err, out)
			}
		} else if err != nil || out.Handle != tc.id || out.Outputs["class_id"] != tc.id || out.Outputs["class_name"] != tc.name || out.Outputs["class_label"] != tc.label {
			t.Fatal(tc, out, err)
		}
	}
	for _, withTools := range []bool{false, true} {
		m := modelFixture{chunks: []provider.Chunk{modelDelta("prefix "+answerJSON, 9)}}
		if withTools {
			m.schema = engine.Fields{"features": []string{"tool-call"}}
			m.chunks = []provider.Chunk{modelDelta("", 0), modelDelta("", 9)}
			for i, s := range []string{answerJSON[:22], answerJSON[22:]} {
				fn := engine.Fields{"arguments": s}
				tool := engine.Fields{"function": fn}
				if i == 0 {
					tool["id"] = "id"
					fn["name"] = "extract_parameters"
				}
				m.chunks[i].Delta.Message["tool_calls"] = []any{tool}
			}
		}
		out, err := nodes.ParameterExtractor(m.runtime())(t.Context(), invocation(t, parameterConfig, pool), noText)
		if err != nil || out.Outputs["__is_success"] != 1 || out.Outputs["__reason"] != nil || out.Outputs["score"] != int64(9) || out.Outputs["flag"] != true || out.Usage.Total != 9 {
			t.Fatal(out, err)
		}
		if out.Outputs["flags"].(engine.Value).Kind() != engine.ArrayBoolean || out.Outputs["entries"].(engine.Value).Kind() != engine.ArrayObject || !slices.Equal(out.Outputs["nums"].(engine.Value).Raw().([]any), []any{int64(1), 2.5, int64(1)}) {
			t.Fatal(out)
		}
		r := m.calls[0]
		if r.Stream || !strings.Contains(r.Messages[0]["content"].(string), "only extract account") || !strings.Contains(r.Messages[len(r.Messages)-1]["content"].(string), "How to sign in?") {
			t.Fatal("invalid extractor messages")
		}
		if withTools {
			if len(r.Tools) != 1 || r.Tools[0]["name"] != "extract_parameters" || len(r.Messages) != 10 || r.Messages[3]["role"] != "tool" {
				t.Fatal(r.Tools, len(r.Messages))
			}
			prompts := out.Process["prompts"].([]engine.Fields)
			if len(prompts) != len(r.Messages) || prompts[2]["tool_calls"] == nil || prompts[3]["text"] != r.Messages[3]["content"] || prompts[0]["files"] == nil {
				t.Fatal(prompts)
			}
			if text := r.Messages[len(r.Messages)-1]["content"].(string); !strings.Contains(text, `{"type": "object", "properties": {"flag": {"description": "", "type": "boolean"}, "score":`) {
				t.Fatal(text)
			}
			spec := r.Tools[0]["parameters"].(engine.Fields)
			fields := spec["properties"].(engine.Fields)
			if fields["color"].(engine.Fields)["type"] != "string" || fields["flag"].(engine.Fields)["type"] != "boolean" || fields["nums"].(engine.Fields)["items"].(engine.Fields)["type"] != "number" || !slices.Equal(spec["required"].([]string), []string{"flag", "score"}) {
				t.Fatal(fields)
			}
		} else if len(r.Tools) != 0 || len(r.Messages) != 6 {
			t.Fatal(r.Tools, len(r.Messages))
		}
	}
}

func TestExtractorDiagnosticsAndDefaults(t *testing.T) {
	for _, tc := range []struct {
		text, problem string
		flag          bool
		score         int64
	}{
		{strings.Replace(answerJSON, "true", "1", 1), "Invalid value for parameter flag", true, 9},
		{strings.Replace(answerJSON, "9", `"4"`, 1), "expected segment type: number", true, 4},
		{strings.Replace(answerJSON, "blue", "yellow", 1), "Invalid `select` value", true, 9},
		{strings.Replace(answerJSON, `["a"]`, `["a",13]`, 1), "actual_type: array[any], python_type: <class 'list'>, value: ['a', 13]", true, 9},
		{strings.Replace(answerJSON, `"score"`, `"other"`, 1), "Parameter score is required", true, 0},
		{"no result", "Invalid number of parameters", false, 0},
	} {
		m := modelFixture{chunks: []provider.Chunk{modelDelta(tc.text, 8)}}
		out, err := nodes.ParameterExtractor(m.runtime())(t.Context(), invocation(t, parameterConfig, nil), nil)
		if err != nil || out.Outputs["__is_success"] != 0 || !strings.Contains(out.Outputs["__reason"].(string), tc.problem) || out.Outputs["score"] != tc.score || out.Outputs["flag"] != tc.flag || out.Outputs["tags"].(engine.Value).Kind() != engine.ArrayString {
			t.Fatal(tc, out, err)
		}
	}
	m := modelFixture{err: provider.ErrDaemon}
	rt := m.runtime()
	if out, err := nodes.ParameterExtractor(rt)(t.Context(), invocation(t, parameterConfig, nil), nil); !errors.Is(err, provider.ErrDaemon) || out.Outputs["__reason"] != "Failed to invoke model" {
		t.Fatal(out, err)
	}
	for _, bad := range []string{strings.Replace(parameterConfig, `"flag"`, `"__reason"`, 1), strings.Replace(parameterConfig, `"bool"`, `"file"`, 1)} {
		if _, err := nodes.ParameterExtractor(rt)(t.Context(), invocation(t, bad, nil), nil); err == nil || len(m.calls) != 1 {
			t.Fatal(bad, err)
		}
	}
}
