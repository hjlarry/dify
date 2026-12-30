package usecase

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

type parallelClient func(context.Context, string) (string, error)

func (c parallelClient) Schema(context.Context, provider.Model) (provider.Object, error) {
	return nil, errors.New("unexpected schema lookup")
}
func (c parallelClient) InvokeLLM(ctx context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	_, s, _ := strings.Cut(r.Messages[1]["content"].(string), "id=")
	id, _, _ := strings.Cut(s, ",")
	reply, err := c(ctx, id)
	if err != nil {
		return err
	}
	var chunk provider.Chunk
	chunk.Delta.Message = provider.Object{"content": reply}
	return emit(chunk)
}

func builderPlan(count int) generation.Builder {
	p := generation.Plan{Mode: "workflow"}
	for i := range count {
		p.Nodes = append(p.Nodes, provider.Object{"id": strconv.Itoa(i), "node_type": "code", "action": "keep"})
	}
	return generation.NewBuilder(p, generation.Request{Current: &generation.Graph{Nodes: []provider.Object{{"id": "0"}}}}, "demo", "model", "chat", "", nil)
}

func TestBuildParallel(t *testing.T) {
	for _, limit := range []int{0, 1, 3, 32} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var started atomic.Int32
				gate := make(chan struct{})
				g := Generator{BuilderWorkers: limit, Client: parallelClient(func(ctx context.Context, id string) (string, error) {
					started.Add(1)
					<-gate
					return fmt.Sprintf(`{"config":{"built":%q}}`, id), nil
				})}
				plan := builderPlan(14)
				done := make(chan struct{})
				go func() {
					defer close(done)
					cfg, err := g.Build(t.Context(), plan)
					if err != nil || len(cfg) != 13 || cfg["0"] != nil {
						t.Error(len(cfg), err)
						return
					}
					for id, v := range cfg {
						if id != v["built"] {
							t.Error(id, v)
						}
					}
				}()
				synctest.Wait()
				want := min(13, limit)
				if want == 0 {
					want = 6
				}
				if int(started.Load()) != want {
					t.Error("in-flight", started.Load(), want)
				}
				close(gate)
				<-done
				if started.Load() != 13 {
					t.Fatal("changed node count", started.Load())
				}
			})
		})
	}
}

func TestBuildCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var started atomic.Int32
		g := Generator{BuilderWorkers: 2, Client: parallelClient(func(ctx context.Context, id string) (string, error) {
			started.Add(1)
			if id == "1" {
				<-gate
				return "", errors.New("private")
			}
			<-ctx.Done()
			return "", ctx.Err()
		})}
		go func() {
			cfg, err := g.Build(t.Context(), builderPlan(12))
			if cfg != nil || err == nil || err.Code != "MODEL_ERROR" || strings.Contains(err.Detail, "private") {
				t.Error(cfg, err)
			}
		}()
		synctest.Wait()
		if started.Load() != 2 {
			t.Error(started.Load())
		}
		close(gate)
		synctest.Wait()
		if started.Load() != 2 {
			t.Error("queued work dispatched", started.Load())
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := g.Build(ctx, builderPlan(14)); err == nil || started.Load() != 2 {
			t.Error(err, started.Load())
		}
	})
}

type templateParser struct {
	unavailable bool
}

func (p templateParser) ParseTemplate(_ context.Context, src string) (bool, error) {
	if p.unavailable {
		return false, errors.New("private")
	}
	return src == "{{ alias }}", nil
}

func TestBuildCorrection(t *testing.T) {
	const malformed = `{"config":{"template":"{{#x.y#}}"}}`
	const valid = `{"config":{"template":"{{ alias }}"}}`
	const wrapped = `{"config":{"data":{}}}`
	plan := builderPlan(2)
	plan.Plan.Nodes[1]["node_type"] = "template-transform"
	for _, c := range []struct {
		responses []any
		down      bool
		want      string
	}{
		{[]any{malformed, valid}, false, ""},
		{[]any{wrapped, valid}, false, ""},
		{[]any{"[]", malformed, valid}, false, "INVALID_SCHEMA"},
		{[]any{malformed, "[]", valid}, false, "INVALID_JSON"},
		{[]any{valid, valid}, true, "MODEL_ERROR"},
	} {
		client := &plannerClient{responses: c.responses}
		g := Generator{Client: client, Templates: templateParser{c.down}, Parameters: provider.Object{"max_tokens": 100}}
		cfg, issue := g.Build(t.Context(), plan)
		if c.want == "" {
			if issue != nil || cfg["1"]["template"] != "{{ alias }}" {
				t.Fatal(cfg, issue)
			}
		} else if cfg != nil || issue == nil || issue.Code != c.want || strings.Contains(issue.Detail, "private") {
			t.Fatal(cfg, issue)
		}
		if c.down {
			if len(client.calls) != 1 {
				t.Fatal("retried unavailable template validation")
			}
			continue
		}
		if len(client.calls) != 2 || len(client.calls[1].Messages) != 3 || !strings.Contains(client.calls[1].Messages[2]["content"].(string), "Builder 1") || client.calls[1].Parameters["max_tokens"] != 100 {
			t.Fatal("incorrect correction budget")
		}
	}
	client := &plannerClient{}
	if cfg, err := (Generator{Client: client}).Build(t.Context(), builderPlan(1)); err != nil || len(cfg) != 0 || len(client.calls) != 0 {
		t.Fatal("kept-only graph invoked provider")
	}
}
