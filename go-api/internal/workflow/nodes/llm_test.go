package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type modelFixture struct {
	tenant string
	schema engine.Fields
	chunks []provider.Chunk
	err    error
	calls  []provider.LLMRequest
}

func (m *modelFixture) Schema(_ context.Context, model provider.Model) (provider.Object, error) {
	if model.Tenant != m.tenant || model.User != "caller" || model.ID.Name != "openai" || model.Name != "chat" {
		return nil, provider.ErrInvalid
	}
	if m.schema == nil {
		return engine.Fields{}, nil
	}
	return m.schema, nil
}
func (m *modelFixture) InvokeLLM(ctx context.Context, request provider.LLMRequest, emit func(provider.Chunk) error) error {
	m.calls = append(m.calls, request)
	for _, chunk := range m.chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(chunk); err != nil {
			return err
		}
	}
	return m.err
}

func (m *modelFixture) runtime() nodes.ModelRuntime {
	if m.tenant == "" {
		m.tenant = "tenant"
	}
	return nodes.ModelRuntime{Client: m, Resolve: func(_ context.Context, target provider.Target) (provider.Model, error) {
		return provider.Model{Dispatch: provider.Dispatch{Tenant: m.tenant, User: "caller", ID: target.Provider, Credentials: provider.Credentials{"key": "fixture-private"}}, Type: target.Type, Name: target.Model}, nil
	}}
}
func modelDelta(content any, usage int) provider.Chunk {
	var c provider.Chunk
	c.Model = "chat"
	c.Delta.Message = engine.Fields{"content": content, "role": "assistant"}
	if usage > 0 {
		c.Delta.Usage = engine.Fields{"total_tokens": usage, "prompt_tokens": 1, "completion_tokens": usage - 1}
		c.Delta.FinishReason = "stop"
	}
	return c
}

type modelFileStore struct {
	loaded []string
	saved  []string
}

func (s *modelFileStore) Load(_ context.Context, f engine.File, limit int64) ([]byte, error) {
	s.loaded = append(s.loaded, f.Reference)
	return []byte("image"), nil
}
func (s *modelFileStore) Store(_ context.Context, name, media string, data []byte) (engine.File, error) {
	s.saved = append(s.saved, name+"|"+media+"|"+string(data))
	return engine.File{Type: "image", Filename: name, TransferMethod: "tool_file", Reference: "image", URL: "/signed/tool"}, nil
}

func TestModelFilesHistoryAndContext(t *testing.T) {
	pool := engine.NewPool()
	key, _ := engine.Typed(engine.Secret, "private")
	image := engine.File{Type: "image", Reference: "one", TransferMethod: "local_file", Filename: "scan.png", MIMEType: "image/png"}
	doc := engine.File{Type: "document", Reference: "two", TransferMethod: "local_file", Filename: "file.pdf", MIMEType: "application/pdf"}
	for k, v := range (engine.Fields{"question": "你好", "key": key, "choice": "0.7", "enabled": "false", "files": []engine.File{image, doc}, "records": []any{engine.Fields{"content": "retrieval {{#s.key#}}", "summary": "summary", "metadata": engine.Fields{"_source": "knowledge", "segment_id": "seg"}}}}) {
		if err := pool.Set(engine.Selector{"s", k}, v); err != nil {
			t.Fatal(err)
		}
	}
	m := modelFixture{schema: engine.Fields{"features": []string{"vision"}}, chunks: []provider.Chunk{
		modelDelta("<thi", 0), modelDelta("nk>upstream</think>", 3), modelDelta([]any{engine.Fields{"type": "text", "data": "回答"}, engine.Fields{"type": "image", "format": "png", "mime_type": "image/png", "base64_data": "cGlj"}}, 8),
	}}
	rt := m.runtime()
	files := &modelFileStore{}
	rt.Files = files
	rt.History = func(_ context.Context, m provider.Model, limit int) ([]nodes.Turn, error) {
		if limit != 1 {
			t.Fatal(limit)
		}
		return []nodes.Turn{{User: "older", Assistant: "old"}, {User: "last", Assistant: "reply"}}, nil
	}
	rt.Attachments = func(_ context.Context, id string) ([]engine.File, error) {
		if id != "seg" {
			t.Fatal(id)
		}
		f := image
		f.Reference = "attachment"
		return []engine.File{f}, nil
	}
	rt.Renderer = renderCall(func(_ context.Context, src string, params engine.Fields) (string, error) {
		if src != "{{ key }}" || params["key"] != "private" {
			t.Fatal(src, params)
		}
		return "rendered private", nil
	})
	in := invocation(t, `{"type":"llm","model":{"provider":"openai","name":"chat","mode":"chat","completion_params":{"temperature":"{{#s.choice#}}","switch":"{{#s.enabled#}}","stop":["END"]}},"prompt_config":{"jinja2_variables":[{"variable":"key","value_selector":["s","key"]}]},"prompt_template":[{"role":"system","text":"{{#context#}}. key={{#s.key#}}"},{"role":"assistant","edition_type":"jinja2","jinja2_text":"{{ key }}"}],"memory":{"window":{"enabled":true,"size":1},"query_prompt_template":"{{#s.question#}}"},"context":{"enabled":true,"variable_selector":["s","records"]},"vision":{"enabled":true,"configs":{"detail":"low","variable_selector":["s","files"]}},"reasoning_format":"separated"}`, pool)
	var stream []engine.Chunk
	result, err := nodes.LLM(rt)(t.Context(), in, func(c engine.Chunk) error { stream = append(stream, c); return nil })
	if err != nil || len(m.calls) != 1 {
		t.Fatal(result, err)
	}
	r := m.calls[0]
	if !r.Stream || r.Parameters["temperature"] != 0.7 || r.Parameters["switch"] != false || r.Parameters["stop"] != nil || !slices.Equal(r.Stop, []string{"END"}) {
		t.Fatal(r.Parameters, r.Stop)
	}
	if len(r.Messages) != 5 || r.Messages[0]["content"] != "summary\nretrieval {{#s.key#}}. key=private" || r.Messages[1]["content"] != "rendered private" || r.Messages[2]["content"] != "last" || r.Messages[3]["content"] != "reply" {
		t.Fatal(r.Messages)
	}
	items := r.Messages[4]["content"].([]any)
	if len(items) != 3 || items[0].(engine.Fields)["detail"] != "low" || items[1].(engine.Fields)["base64_data"] != "aW1hZ2U=" || items[2].(engine.Fields)["data"] != "你好" {
		t.Fatal(items)
	}
	if !slices.Equal(files.loaded, []string{"one", "attachment"}) || !slices.Equal(files.saved, []string{"model.png|image/png|pic"}) {
		t.Fatal(files)
	}
	b, err := json.Marshal(result)
	if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "aW1hZ2U=") {
		t.Fatal(string(b), err)
	}
	if result.Usage.Total != 8 || result.Outputs["text"] != "回答![](/signed/tool)" || result.Outputs["reasoning_content"] != "upstream" || result.Outputs["files"].(engine.Value).Kind() != engine.ArrayFile {
		t.Fatal(result)
	}
	if len(stream) != 5 || !stream[0].Reasoning || stream[1].Text != "回答" || stream[2].Text != "![](/signed/tool)" || !stream[3].Reasoning || !stream[3].Final || !stream[4].Final || stream[4].Reasoning {
		t.Fatal(stream)
	}
}

func TestModelStructuredOutput(t *testing.T) {
	data := `{"type":"llm","model":{"provider":"openai","name":"chat","mode":"chat"},"prompt_template":[{"role":"system","text":"system"},{"role":"user","text":"hello"}],"structured_output_enabled":true,"structured_output":{"schema":{"type":"object","required":["answer"],"properties":{"answer":{"type":"integer"}}}}}`
	for _, native := range []bool{false, true} {
		m := modelFixture{schema: engine.Fields{"features": []string{}, "parameter_rules": []any{engine.Fields{"name": "response_format", "options": []string{"json_schema", "json_object"}}}}, chunks: []provider.Chunk{modelDelta(`<think>{"answer":0}</think>`, 0), modelDelta("```json\n{\"answer\":42}\n```", 10)}}
		if native {
			m.schema["features"] = []string{"structured-output"}
		}
		result, err := nodes.LLM(m.runtime())(t.Context(), invocation(t, data, nil), nil)
		if err != nil || result.Outputs["structured_output"].(engine.Fields)["answer"] != json.Number("42") {
			t.Fatal(result, err)
		}
		r := m.calls[0]
		if native {
			if r.Parameters["response_format"] != "json_schema" || !strings.Contains(r.Parameters["json_schema"].(string), "llm_response") || len(r.Messages) != 2 {
				t.Fatal(r.Parameters, r.Messages)
			}
		} else if r.Parameters["response_format"] != "json_object" || !strings.Contains(r.Messages[0]["content"].(string), "answer") || len(r.Messages) != 2 {
			t.Fatal(r.Parameters, r.Messages)
		}
	}
	for _, tc := range []struct {
		data, content string
		wantCalls     int
	}{
		{data, `{"answer":"1"}`, 1}, {data, `{}`, 1}, {data, "no JSON", 1},
		{strings.Replace(data, `"type":"integer"`, `"$ref":"http://127.0.0.1:9999/schema"`, 1), "", 0},
		{strings.Replace(data, `"type":"integer"`, `"type":"invalid"`, 1), "", 0},
	} {
		m := modelFixture{chunks: []provider.Chunk{modelDelta(tc.content, 11)}}
		out, err := nodes.LLM(m.runtime())(t.Context(), invocation(t, tc.data, nil), func(c engine.Chunk) error {
			if c.Final {
				t.Fatal("final emitted on invalid output")
			}
			return nil
		})
		var node *engine.NodeError
		if !errors.As(err, &node) || node.Type != "LLMNodeError" || len(m.calls) != tc.wantCalls || out.Outputs != nil || out.Usage.Total != int64(tc.wantCalls*11) {
			t.Fatal(out, len(m.calls), err)
		}
	}
}

func TestCompletionHistoryAndModelFailures(t *testing.T) {
	m := modelFixture{chunks: []provider.Chunk{modelDelta("first", 5), modelDelta("second", 8)}}
	rt := m.runtime()
	rt.History = func(_ context.Context, _ provider.Model, limit int) ([]nodes.Turn, error) {
		if limit != 500 {
			t.Fatal(limit)
		}
		return []nodes.Turn{{User: "last", Assistant: "ok"}}, nil
	}
	data := `{"type":"llm","prompt_template":{"text":"#histories#\nstart"},"model":{"name":"chat","provider":"openai","mode":"completion"},"memory":{"query_prompt_template":"now","role_prefix":{"user":"U","assistant":"A"},"window":{"enabled":false,"size":10000}}}`
	in := invocation(t, data, nil)
	disconnect := errors.New("disconnect")
	out, err := nodes.LLM(rt)(t.Context(), in, func(c engine.Chunk) error { return disconnect })
	if !errors.Is(err, disconnect) || out.Usage.Total != 5 || out.Outputs != nil || m.calls[0].Messages[0]["content"] != "now\nU: last\nA: ok\nstart" {
		t.Fatal(out, err, m.calls)
	}
	m.err = provider.ErrDaemon
	out, err = nodes.LLM(rt)(t.Context(), in, nil)
	if !errors.Is(err, provider.ErrDaemon) || out.Usage.Total != 8 || out.Outputs != nil {
		t.Fatal(out, err)
	}
	for _, bad := range []string{
		strings.Replace(data, "#histories#", "{{#s.missing#}}", 1),
		strings.Replace(data, "role_prefix", "absent", 1),
		strings.Replace(data, "completion", "unsupported", 1),
	} {
		if _, err := nodes.LLM(rt)(t.Context(), invocation(t, bad, nil), nil); err == nil || len(m.calls) != 2 {
			t.Fatal(bad, err)
		}
	}
}
func (*modelFixture) LLMTokens(_ context.Context, _ provider.Model, messages, _ []provider.Object) (int, error) {
	return len(messages), nil
}

func TestPluginOutputSchema(t *testing.T) {
	schema := engine.Fields{"type": "object", "additionalProperties": false, "items": []any{engine.Fields{"additionalProperties": true}}}
	rule := []engine.Fields{{"name": "json_schema"}, {"name": "response_format", "options": []string{"json_schema", "json_object"}}}
	for _, tc := range []struct {
		provider, model, format string
		features                []string
	}{
		{"demo", "test", "json_schema", nil},
		{"demo", "test", "json_object", []string{}},
		{"ollama", "llama", "json_schema", []string{"structured-output"}},
		{"demo", "gemini-pro", "json_schema", nil},
	} {
		var r provider.LLMRequest
		r.Name = tc.model
		r.ID.Name = tc.provider
		decl := engine.Fields{"parameter_rules": rule, "features": tc.features}
		if err := nodes.PrepareStructuredOutput(&r, decl, schema); err != nil || r.Parameters["response_format"] != tc.format {
			t.Fatal(tc, err, r.Parameters)
		}
		raw, _ := r.Parameters["json_schema"].(string)
		switch {
		case tc.format == "json_object":
			if raw != "" || len(r.Messages) != 1 {
				t.Fatal(r)
			}
		case tc.model == "gemini-pro":
			if strings.Contains(raw, "additionalProperties") || !strings.Contains(raw, "items") {
				t.Fatal(raw)
			}
		case tc.provider == "ollama":
			if strings.Contains(raw, "llm_response") || !strings.Contains(raw, "additionalProperties") {
				t.Fatal(raw)
			}
		default:
			if !strings.Contains(raw, "llm_response") {
				t.Fatal(raw)
			}
		}
	}
	if schema["additionalProperties"] != false {
		t.Fatal("mutated schema")
	}
	for _, text := range []string{`[null,{"x":"ok"}]`, `{'x': 'ok',}`, `<think>{"x":"bad"}</think>{"x":"ok"}`} {
		if got := nodes.StructuredAnswer(text); got["x"] != "ok" {
			t.Fatal(text, got)
		}
	}
}
