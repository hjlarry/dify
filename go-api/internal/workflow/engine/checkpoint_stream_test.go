package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestResumeResponseCursor(t *testing.T) {
	for _, tc := range []struct{ template, prefix, full string }{
		{"前{{#m.text#}}:{{#h.action#}}|{{#m.text#}}", "前你好:", "前你好:ok|你好"},
		{"前{{#h.action#}}:{{#m.text#}}!", "前", "前ok:你好!"},
	} {
		p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"m","data":{"type":"llm"}},{"id":"h","data":{"type":"human-input"}},{"id":"a","data":{"type":"answer","answer":"`+tc.template+`"}}],"edges":[{"source":"s","target":"m"},{"source":"s","target":"h"},{"source":"m","target":"a"},{"source":"h","sourceHandle":"go","target":"a"}]}`)
		var text strings.Builder
		var last int64
		visible := func(_ context.Context, e engine.Event) error {
			if e.Sequence != last+1 || e.Kind != engine.NodeRunStreamChunk {
				return errors.New("bad cursor")
			}
			last = e.Sequence
			text.WriteString(e.Chunk.Text)
			return nil
		}
		reg := engine.Registry{
			key("start"): nodes.Start, key("answer"): nodes.Answer,
			key("llm"): func(_ context.Context, _ engine.Invocation, emit engine.Emit) (engine.Result, error) {
				for _, word := range []string{"你", "好"} {
					if err := emit(engine.Chunk{Selector: engine.Selector{"m", "text"}, Text: word, Final: word == "好"}); err != nil {
						return engine.Result{}, err
					}
				}
				return engine.Result{Outputs: engine.Fields{"text": "你好"}}, nil
			},
			key("human-input"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
				if in.SessionID == "" {
					return engine.Result{Await: engine.Pause{SessionID: in.ID}}, nil
				}
				return engine.Result{Handle: "go", Outputs: engine.Fields{"action": "ok"}}, nil
			},
		}
		out, err := (engine.Engine{Registry: reg, Visible: visible}).Run(t.Context(), p, nil, nil)
		if err != nil || out.Status != engine.Paused || text.String() != tc.prefix {
			t.Fatal(out.Status, text.String(), err)
		}
		delete(reg, key("llm"))
		if _, err := (engine.Engine{Registry: reg, Visible: visible, MaxBufferBytes: 1}).Resume(t.Context(), p, out.Checkpoint, nil); !errors.Is(err, engine.ErrResponseBuffer) {
			t.Fatal("lost buffer policy", err)
		}
		out, err = (engine.Engine{Registry: reg, Visible: visible}).Resume(t.Context(), p, out.Checkpoint, nil)
		if err != nil || text.String() != tc.full || out.Outputs["answer"] != tc.full {
			t.Fatal(err, text.String(), out.Outputs)
		}
	}
}

func TestResumeBufferedChildReply(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},
 {"id":"each","data":{"type":"iteration","start_node_id":"begin","is_parallel":true,"parallel_nums":2,"iterator_selector":["s","items"],"output_selector":["a","answer"]}},
 {"id":"begin","parentId":"each","data":{"type":"iteration-start"}},
 {"id":"h","parentId":"each","data":{"type":"human-input"}},
 {"id":"a","parentId":"each","data":{"type":"answer","answer":"[{{#each.item#}}]"}},
 {"id":"last","data":{"type":"answer","answer":"!"}}
 ],"edges":[{"source":"s","target":"each"},{"source":"begin","target":"h"},{"source":"h","sourceHandle":"go","target":"a"},{"source":"each","target":"last"}]}`)
	pool := engine.NewPool(p.Namespaces()...)
	put(t, pool, engine.Selector{"s", "items"}, []string{"one", "two"})
	settled := make(chan struct{})
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	reg := engine.Registry{key("start"): nodes.Start, key("answer"): nodes.Answer, key("iteration"): nodes.Iteration, key("human-input"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		item, _ := in.Variables.Get(engine.Selector{"each", "item"})
		if item.Text() == "one" && in.SessionID == "" {
			select {
			case <-ctx.Done():
				return engine.Result{}, ctx.Err()
			case <-settled:
			}
			return engine.Result{Await: engine.Pause{SessionID: in.ID}}, nil
		}
		return engine.Result{Handle: "go"}, nil
	}}
	var text strings.Builder
	visible := func(_ context.Context, e engine.Event) error { text.WriteString(e.Chunk.Text); return nil }
	out, err := (engine.Engine{Registry: reg, Visible: visible}).Run(ctx, p, pool, func(_ context.Context, e engine.Event) error {
		if e.Kind == engine.FrameFinished && e.FrameID != "root" {
			close(settled)
		}
		return nil
	})
	if err != nil || text.Len() != 0 || out.Status != engine.Paused {
		t.Fatal(out.Status, err, text.String())
	}
	out, err = (engine.Engine{Registry: reg, Visible: visible}).Resume(ctx, p, out.Checkpoint, nil)
	if err != nil || text.String() != "[one][two]!" || out.Outputs["answer"] != "[two]!" {
		t.Fatal(out, err, text.String())
	}
}
