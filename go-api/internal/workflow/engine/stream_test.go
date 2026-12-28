package engine_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestResponseStreamReachability(t *testing.T) {
	p := plan(t, `{"nodes":[
  {"id":"s","data":{"type":"start"}},
  {"id":"model","data":{"type":"llm"}},
  {"id":"choose","data":{"type":"if-else"}},
  {"id":"public","data":{"type":"answer","answer":"{{#model.text#}}!"}},
  {"id":"private","data":{"type":"answer","answer":"{{#model.internal#}}, {{#env.password#}}"}}
 ],"edges":[{"source":"s","target":"model"},{"source":"model","target":"choose"},
  {"source":"choose","target":"public","sourceHandle":"yes"},{"source":"choose","target":"private","sourceHandle":"no"}]}`)
	vars := engine.NewPool()
	put(t, vars, engine.Selector{"env", "password"}, "private")
	model := func(_ context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		for _, k := range []string{"debug", "internal", "text"} {
			if err := emit(engine.Chunk{Selector: engine.Selector{in.Node.ID, k}, Text: k, Final: true}); err != nil {
				return engine.Result{}, err
			}
		}
		return engine.Result{Inputs: engine.Fields{"api_key": "hidden"}, Outputs: engine.Fields{"internal": "hidden", "text": "text"}}, nil
	}
	choose := func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
		return engine.Result{Handle: "yes"}, nil
	}
	reg := engine.Registry{key("start"): nodes.Start, key("llm"): model, key("if-else"): choose, key("answer"): nodes.Answer}
	reached := false
	var chunks []string
	stream := engine.NewResponseStream(p, func(_ context.Context, e engine.Event) error {
		if !reached || e.Kind != engine.NodeRunStreamChunk || len(e.Writes) != 0 || e.Result.Inputs != nil || e.Outcome.Outputs != nil || e.NodeID == "private" || e.Sequence != int64(len(chunks)+1) {
			t.Errorf("private or premature event: %+v", e)
		}
		chunks = append(chunks, e.Chunk.Text)
		e.Chunk.Selector[0] = "tamper"
		return nil
	})
	out, err := (engine.Engine{Registry: reg}).Run(t.Context(), p, vars, func(ctx context.Context, e engine.Event) error {
		if e.Kind == engine.GraphEdgeTaken && e.Edge.Target == "public" {
			reached = true
		}
		return stream.Observe(ctx, e)
	})
	if err != nil || out.Outputs["answer"] != "text!" || !slices.Equal(chunks, []string{"text", "!"}) {
		t.Fatal(out, err, chunks)
	}
}

const parallelReply = `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"first","data":{"type":"llm"}},
 {"id":"second","data":{"type":"llm"}},
 {"id":"answer","data":{"type":"answer","answer":"{{#first.text#}} / {{#second.text#}} + {{#first.text#}}"}},
 {"id":"after","data":{"type":"answer","answer":"。"}}
],"edges":[{"source":"s","target":"first"},{"source":"s","target":"second"},{"source":"first","target":"answer"},{"source":"second","target":"answer"},{"source":"answer","target":"after"}]}`

func TestParallelAnswerOrdering(t *testing.T) {
	p := plan(t, parallelReply)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	secondDone, firstVisible := make(chan struct{}), make(chan struct{})
	var chunks []string
	var markers []bool
	var firstFinished atomic.Bool
	model := func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		path := engine.Selector{in.Node.ID, "text"}
		if in.Node.ID == "first" {
			select {
			case <-ctx.Done():
				return engine.Result{}, ctx.Err()
			case <-secondDone:
			}
			if err := emit(engine.Chunk{Selector: path, Text: "你"}); err != nil {
				return engine.Result{}, err
			}
			select {
			case <-ctx.Done():
				return engine.Result{}, ctx.Err()
			case <-firstVisible:
			}
			if err := emit(engine.Chunk{Selector: path, Text: "好"}); err != nil {
				return engine.Result{}, err
			}
			firstFinished.Store(true)
			if err := emit(engine.Chunk{Selector: path, Final: true}); err != nil {
				return engine.Result{}, err
			}
			return engine.Result{Outputs: engine.Fields{"text": "你好"}}, nil
		}
		if err := emit(engine.Chunk{Selector: path, Text: "world", Final: true}); err != nil {
			return engine.Result{}, err
		}
		close(secondDone)
		return engine.Result{Outputs: engine.Fields{"text": "world"}}, nil
	}
	stream := engine.NewResponseStream(p, func(_ context.Context, e engine.Event) error {
		if len(chunks) == 0 {
			if e.Chunk.Text != "你" || firstFinished.Load() {
				t.Error("wrong or delayed first token")
			}
			close(firstVisible)
		}
		chunks = append(chunks, e.Chunk.Text)
		markers = append(markers, e.Chunk.Final)
		return nil
	})
	e := engine.Engine{Parallelism: 2, Registry: engine.Registry{key("start"): nodes.Start, key("llm"): model, key("answer"): nodes.Answer}}
	out, err := e.Run(ctx, p, nil, stream.Observe)
	if err != nil || out.Outputs["answer"] != "你好 / world + 你好。" || out.Outputs["answer"] != strings.Join(chunks, "") {
		t.Fatal(out, chunks, err)
	}
	if !slices.Equal(chunks, []string{"你", "好", "", " / ", "world", " + ", "你好", "。"}) || !slices.Equal(markers, []bool{false, false, true, false, true, false, true, true}) {
		t.Fatal(chunks, markers)
	}
}

func TestResponseBufferBound(t *testing.T) {
	p := plan(t, parallelReply)
	var visible, calls atomic.Int32
	model := func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		if in.Node.ID == "first" {
			<-ctx.Done()
			return engine.Result{}, ctx.Err()
		}
		for range 100 {
			calls.Add(1)
			if err := emit(engine.Chunk{Selector: engine.Selector{in.Node.ID, "text"}, Text: "out of order"}); err != nil {
				return engine.Result{}, err
			}
		}
		return engine.Result{}, errors.New("overflow accepted")
	}
	stream := engine.NewResponseStream(p, func(context.Context, engine.Event) error { visible.Add(1); return nil })
	stream.MaxBufferBytes = 256
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	out, err := (engine.Engine{Registry: engine.Registry{key("start"): nodes.Start, key("llm"): model, key("answer"): nodes.Answer}}).Run(ctx, p, nil, stream.Observe)
	if !errors.Is(err, engine.ErrResponseBuffer) || out.Status != engine.Failed || visible.Load() != 0 || calls.Load() > 3 {
		t.Fatal(err, out, calls.Load(), visible.Load())
	}
}

func TestDiscardRejectedReplyBuffer(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"model","data":{"type":"llm"}},{"id":"if","data":{"type":"if-else"}},{"id":"x","data":{"type":"answer","answer":"{{#model.x#}}"}},{"id":"y","data":{"type":"answer","answer":"{{#model.y#}}"}}],"edges":[{"source":"s","target":"model"},{"source":"model","target":"if"},{"id":"x","source":"if","target":"x","sourceHandle":"yes"},{"id":"y","source":"if","target":"y","sourceHandle":"no"}]}`)
	var chunks []string
	stream := engine.NewResponseStream(p, func(_ context.Context, e engine.Event) error { chunks = append(chunks, e.Chunk.Text); return nil })
	stream.MaxBufferBytes = 80
	feed := func(e engine.Event) {
		t.Helper()
		e.FrameID = "root"
		if err := stream.Observe(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	feed(engine.Event{Kind: engine.FrameStarted, RootID: "s"})
	feed(engine.Event{Kind: engine.NodeRunStreamChunk, NodeID: "model", Chunk: engine.Chunk{Selector: engine.Selector{"model", "y"}, Text: "discard"}})
	edges := p.Outgoing("if")
	feed(engine.Event{Kind: engine.GraphEdgeSkipped, Edge: edges[1]})
	for range 5 {
		feed(engine.Event{Kind: engine.NodeRunStreamChunk, NodeID: "model", Chunk: engine.Chunk{Selector: engine.Selector{"model", "y"}, Text: "discard more"}})
	}
	feed(engine.Event{Kind: engine.NodeRunStreamChunk, NodeID: "model", Chunk: engine.Chunk{Selector: engine.Selector{"model", "x"}, Text: "show", Final: true}})
	if len(chunks) != 0 {
		t.Fatal("ungated text", chunks)
	}
	feed(engine.Event{Kind: engine.GraphEdgeTaken, Edge: edges[0]})
	if !slices.Equal(chunks, []string{"show"}) {
		t.Fatal(chunks)
	}
}
