package workflow_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type speechHost struct {
	t     *testing.T
	calls []string
	deny  bool
}

func (s *speechHost) Resolve(_ context.Context, scope provider.Scope, key provider.Target) (provider.Model, error) {
	if scope.Tenant != "tenant" || scope.Account != "" || key.Provider.String() != "org/example/speech" || key.Model != "model" {
		s.t.Fatal(scope, key)
	}
	return provider.Model{Dispatch: provider.Dispatch{Tenant: scope.Tenant, ID: key.Provider, Identifier: "org/example:1.0@digest"}, Type: key.Type, Name: key.Model}, nil
}

func (s *speechHost) TextToSpeech(_ context.Context, m provider.Model, text, voice string) ([]byte, string, error) {
	if m.Type != "tts" || m.User != "user" || m.App != "app" || m.CreatedBy != "audio" || text != "hello" || voice != "default-2" {
		s.t.Error(m, text, voice)
	}
	s.calls = append(s.calls, "tts")
	return []byte("OggS"), "audio/ogg", nil
}
func (s *speechHost) Store(_ context.Context, _ string, media string, b []byte) (engine.File, error) {
	if media != "audio/ogg" || string(b) != "OggS" {
		s.t.Error(media, b)
	}
	s.calls = append(s.calls, "store")
	return engine.File{Type: "audio", TransferMethod: "tool_file", MIMEType: media, Reference: "owned", Size: 4}, nil
}
func (s *speechHost) Load(_ context.Context, f engine.File, limit int64) ([]byte, error) {
	s.calls = append(s.calls, "load")
	if f.Reference != "owned" || limit != provider.MaxAudioBytes || s.deny {
		return nil, errors.New("private upstream failure")
	}
	return []byte("OggS"), nil
}
func (s *speechHost) SpeechToText(_ context.Context, m provider.Model, b []byte) (string, error) {
	if m.Type != "speech2text" || m.User != "user" || m.CreatedBy != "audio" || string(b) != "OggS" {
		s.t.Error(m, b)
	}
	s.calls = append(s.calls, "asr")
	return "recognized", nil
}

func TestBundledAudioGraph(t *testing.T) {
	owner := domain.RunOwner{Tenant: "tenant", User: "user", Role: "end-user", App: "app", Workflow: "workflow", Run: "run", Mode: "workflow"}
	host := &speechHost{t: t}
	tools := adapter.ToolProviders{Builtin: usecase.BuiltinTools{Owner: owner}, Resolver: host, Speech: host, Files: host}
	plan, err := workflow.Compiler().Compile([]byte(`{"nodes":[
  {"id":"s","data":{"type":"start"}},
  {"id":"say","data":{"type":"tool","tool_node_version":"2","provider_type":"builtin","provider_id":"audio","tool_name":"tts",
   "tool_configurations":{"model":{"type":"constant","value":"org/example/speech#model"},"voice#org/example/speech#model":{"type":"constant","value":"default-2"},"voice#org/example/speech#other":"unused"},
   "tool_parameters":{"text":{"type":"constant","value":"hello"}}}},
  {"id":"listen","data":{"type":"tool","tool_node_version":"2","provider_type":"builtin","provider_id":"audio","tool_name":"asr",
   "tool_configurations":{"model":"org/example/speech#model"},"tool_parameters":{"audio_file":{"type":"variable","value":["say","files"]}}}},
  {"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["listen","text"]}]}}
 ],"edges":[{"source":"s","target":"say"},{"source":"say","target":"listen"},{"source":"listen","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	reg := engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "tool", Version: "1"}: nodes.Tool(nodes.ToolRuntime{Resolve: tools.Resolve, Files: host}), {Type: "end", Version: "1"}: nodes.End}
	var text []string
	out, err := (engine.Engine{Registry: reg}).Run(t.Context(), plan, engine.NewPool(), func(_ context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunStreamChunk && e.Chunk.Text != "" {
			text = append(text, e.Chunk.Text)
		}
		return nil
	})
	if err != nil || out.Outputs["result"] != "recognized" || !slices.Equal(host.calls, []string{"tts", "store", "load", "asr"}) || !slices.Equal(text, []string{"Audio generated successfully", "recognized"}) {
		t.Fatal(out, err, host.calls, text)
	}
	b, err := tools.Resolve(t.Context(), nodes.ToolSpec{ID: "audio", Name: "asr", Provider: "builtin"})
	if err != nil {
		t.Fatal(err)
	}
	host.deny = true
	_, err = b.Invoke(t.Context(), engine.Fields{"audio_file": engine.File{Type: "audio", Reference: "other"}}, nil)
	var node *engine.NodeError
	if !errors.As(err, &node) || node.Message != "Cannot read audio file" || len(host.calls) != 5 {
		t.Fatal(host.calls, err)
	}
	_, err = b.Invoke(t.Context(), engine.Fields{"audio_file": engine.File{Type: "image"}}, func(m provider.ToolMessage) error {
		if m.Message["text"] != "not a valid audio file" {
			t.Fatal(m)
		}
		return nil
	})
	if err != nil || len(host.calls) != 5 {
		t.Fatal(host.calls, err)
	}
}
