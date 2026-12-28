package engine_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestNestedFrameBoundaries(t *testing.T) {
	parent := plan(t, `{"nodes":[{"id":"start","data":{"type":"start"}},{"id":"job","data":{"type":"tool","provider_type":"workflow"}},{"id":"end","data":{"type":"end","outputs":[{"variable":"visible","value_selector":["job","result"]},{"variable":"owner","value_selector":["conversation","name"]}]}}],"edges":[{"source":"start","target":"job"},{"source":"job","target":"end"}]}`)
	source := plan(t, `{"nodes":[{"id":"start","data":{"type":"start"}},{"id":"job","data":{"type":"llm"}},{"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["job","text"]},{"variable":"internal","value_selector":["conversation","name"]}]}}],"edges":[{"source":"start","target":"job"},{"source":"job","target":"end"}]}`)
	for _, mode := range []string{"success", "budget", "failure", "stop"} {
		t.Run(mode, func(t *testing.T) {
			root := engine.NewPool(parent.Namespaces()...)
			sourceVars := engine.NewPool(source.Namespaces()...)
			put(t, root, engine.Selector{"start", "query"}, "parent")
			put(t, root, engine.Selector{"conversation", "name"}, "owner")
			put(t, root, engine.Selector{"env", "parent"}, "unrelated")
			put(t, sourceVars, engine.Selector{"conversation", "name"}, "child")
			put(t, sourceVars, engine.Selector{"start", "query"}, "child")
			timeout, stop := context.WithTimeout(t.Context(), 4*time.Second)
			defer stop()
			ctx, cancel := context.WithCancelCause(timeout)
			defer cancel(nil)
			llm := func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
				if in.Variables.ByPrefix("start")["query"] != "child" || in.Variables.ByPrefix("env")["parent"] != nil || in.Depth != 1 {
					return engine.Result{}, errors.New("inherited parent state")
				}
				if err := emit(engine.Chunk{Selector: engine.Selector{"job", "text"}, Text: "private stream", Final: true}); err != nil {
					return engine.Result{}, err
				}
				if mode == "stop" {
					<-ctx.Done()
					return engine.Result{}, ctx.Err()
				}
				v, _ := engine.NewValue("private write")
				result := engine.Result{Outputs: engine.Fields{"text": "done"}, Usage: engine.Usage{Prompt: 7, Completion: 4, Total: 11}, Writes: []engine.Write{{Selector: engine.Selector{"conversation", "name"}, Value: v}}}
				if mode == "failure" {
					return result, &engine.NodeError{Type: "ProviderError", Message: "unavailable"}
				}
				return result, nil
			}
			tool := nodes.WorkflowTool(1, func(_ context.Context, in engine.Invocation) (nodes.WorkflowSource, error) {
				if in.Depth != 0 || in.Variables.ByPrefix("start")["query"] != "parent" {
					return nodes.WorkflowSource{}, errors.New("wrong owner")
				}
				return nodes.WorkflowSource{ID: "child-v3", Plan: source, Pool: sourceVars, Registry: engine.Registry{key("start"): nodes.Start, key("llm"): llm, key("end"): nodes.End}}, nil
			})
			runner := engine.Engine{Parallelism: 1, Registry: engine.Registry{key("start"): nodes.Start, key("tool"): tool, key("end"): nodes.End}}
			if mode == "budget" {
				runner.MaxSteps = 3
			}
			var text strings.Builder
			visible := engine.NewResponseStream(parent, func(_ context.Context, e engine.Event) error {
				if e.Hidden || e.FrameID != "root" {
					t.Error("exposed source", e)
				}
				text.WriteString(e.Chunk.Text)
				return nil
			})
			var sourceNodes, closures, privateChunks int
			out, err := runner.Run(ctx, parent, root, func(ctx context.Context, e engine.Event) error {
				if (e.FrameID != "" && e.FrameID != "root") != e.Hidden || e.Hidden && e.SourceID != "child-v3" {
					return fmt.Errorf("misattributed %s", e.Kind)
				}
				if e.Hidden && e.Kind == engine.NodeRunStarted {
					sourceNodes++
				}
				if e.Hidden && e.Kind == engine.NodeRunStreamChunk {
					privateChunks++
					if mode == "stop" {
						cancel(engine.Stop("owner stop"))
					}
				}
				if e.Kind == engine.FrameFinished {
					closures++
				}
				if e.Kind == engine.NodeRunSucceeded && e.NodeType == "tool" {
					if e.Result.Usage.Total != 11 || e.Result.Outputs["text"].(engine.Value).Text() != `{"result": "done", "internal": "private write"}` {
						t.Error(e.Result)
					}
				}
				return visible.Observe(ctx, e)
			})
			if root.ByPrefix("conversation")["name"] != "owner" || sourceVars.ByPrefix("conversation")["name"] != "child" || closures != 2 || timeout.Err() != nil || privateChunks != 1 {
				t.Fatal(out, err, privateChunks, closures)
			}
			if mode != "stop" && out.Usage.Total != 11 {
				t.Fatal("hidden usage", out)
			}
			switch mode {
			case "success":
				if err != nil || out.Steps != 3 || out.TotalSteps != 6 || sourceNodes != 3 || text.String() != "done\nowner" || out.Outputs["visible"] != "done" || out.Outputs["owner"] != "owner" {
					t.Fatal(text.String(), out, err, sourceNodes)
				}
			case "failure":
				if err == nil || out.Exceptions != 1 || out.Status != engine.Failed || out.Error != "unavailable" || text.Len() != 0 {
					t.Fatal(out, err, text.String())
				}
			default:
				if !errors.Is(err, context.Canceled) || out.Status != engine.Aborted || out.TotalSteps != 4 || out.Steps != 2 || text.Len() != 0 {
					t.Fatal(out, err, text.String())
				}
			}
		})
	}
}

func TestWorkflowMaxDepthBeforeLoading(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"rec","data":{"type":"tool"}}],"edges":[{"source":"s","target":"rec"}]}`)
	reg := engine.Registry{key("start"): nodes.Start}
	loads := 0
	reg[key("tool")] = nodes.WorkflowTool(3, func(_ context.Context, in engine.Invocation) (nodes.WorkflowSource, error) {
		loads++
		return nodes.WorkflowSource{ID: "nested", Plan: p, Pool: engine.NewPool(), Registry: reg}, nil
	})
	out, err := (engine.Engine{Registry: reg, Parallelism: 1}).Run(t.Context(), p, nil, nil)
	if err == nil || out.Error != "Max workflow call depth 3 reached." || out.TotalSteps != 8 || loads != 3 || out.Exceptions != 1 {
		t.Fatal(out, err, loads)
	}
}
