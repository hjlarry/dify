package parity

import (
	"context"
	"encoding/json"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// Each fixture supplies deterministic external results independently of the
// trace under comparison. Run the real Go prompt, model and streaming path.
type fixtureModel struct {
	box      *sandbox
	node     string
	response engine.Fields
}

func (f *fixtureModel) runtime() nodes.ModelRuntime {
	return nodes.ModelRuntime{Client: f, Resolve: func(_ context.Context, t provider.Target) (provider.Model, error) {
		return provider.Model{Dispatch: provider.Dispatch{ID: t.Provider}, Name: t.Model, Type: t.Type}, nil
	}}
}
func (*fixtureModel) Schema(context.Context, provider.Model) (engine.Fields, error) {
	return engine.Fields{}, nil
}

func (f *fixtureModel) InvokeLLM(ctx context.Context, request provider.LLMRequest, emit func(provider.Chunk) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.box.mu.Lock()
	f.box.calls = append(f.box.calls, record{"node": f.node, "outputs": f.response})
	f.box.mu.Unlock()
	text, _ := f.response["text"].(string)
	for i, word := range strings.Split(text, " ") {
		if i > 0 {
			word = " " + word
		}
		var c provider.Chunk
		c.Model = request.Name
		c.Delta.Message = engine.Fields{"content": word}
		if err := emit(c); err != nil {
			return err
		}
	}
	var end provider.Chunk
	end.Model = request.Name
	end.Structured, _ = f.response["structured_output"].(engine.Fields)
	end.Delta.Message = engine.Fields{}
	end.Delta.Usage = engine.Fields{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	return emit(end)
}

func (s *sandbox) llm(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
	model := fixtureModel{box: s, node: in.Node.ID}
	if err := json.Unmarshal(s.responses[in.Node.ID], &model.response); err != nil {
		return engine.Result{}, err
	}
	out, err := nodes.LLM(model.runtime())(ctx, in, emit)
	if err != nil {
		return out, err
	}
	// Dify's table-runner mock declares only text and optional structured
	// output. It reports usage separately and substitutes its own inputs.
	out.Inputs = engine.Fields{"mock": "inputs"}
	out.Order = []string{"text"}
	if _, ok := out.Outputs["structured_output"]; ok {
		out.Order = append(out.Order, "structured_output")
	}
	delete(out.Outputs, "finish_reason")
	delete(out.Outputs, "reasoning_content")
	delete(out.Outputs, "usage")
	return out, nil
}
