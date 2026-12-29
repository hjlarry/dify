package parity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestConcurrentRunIsolation(t *testing.T) {
	var config struct{ Graph json.RawMessage }
	if err := json.Unmarshal(corpusFor(t)["parallel_reverse"].Case.Workflow, &config); err != nil {
		t.Fatal(err)
	}
	cache := engine.NewCache(workflow.Compiler(), 16)
	const runs = 24
	var plans [2]*engine.Plan
	var calls sync.Map
	for wave := range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var group sync.WaitGroup
		var arrived atomic.Int32
		release := make(chan struct{})
		registry := nodes.Runtime{}.Registry()
		registry[engine.Key{Type: "llm", Version: "1"}] = func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
			// Hold both branches of every run. No run may finish and release its pool
			// before all tenants have bound their secrets and initialized both workers.
			if arrived.Add(1) == runs*2 {
				close(release)
			}
			select {
			case <-ctx.Done():
				return engine.Result{}, ctx.Err()
			case <-release:
			}
			if _, dup := calls.LoadOrStore(in.ID, in.RunID); dup || in.ID == "" {
				return engine.Result{}, errors.New("execution id reused")
			}
			key, err := in.Variables.Require(engine.Selector{"env", "token"}, engine.Secret)
			if err != nil || !key.Sensitive() || key.Text() != "private/"+in.RunID {
				return engine.Result{}, errors.New("credential crossed a run boundary")
			}
			query, err := in.Variables.Require(engine.Selector{"sys", "query"}, engine.String)
			if err != nil || query.Text() != in.RunID {
				return engine.Result{}, errors.New("query crossed a run boundary")
			}
			for i, part := range []string{query.Text(), "-" + in.Node.ID} {
				if err := emit(engine.Chunk{Selector: engine.Selector{in.Node.ID, "text"}, Text: part, Final: i == 1}); err != nil {
					return engine.Result{}, err
				}
			}
			return engine.Result{Outputs: engine.Fields{"text": query.Text() + "-" + in.Node.ID}, Usage: engine.Usage{Completion: int64(len(in.RunID))}}, nil
		}
		var results [runs]*engine.Plan
		for i := range runs {
			group.Go(func() {
				tenant := fmt.Sprintf("tenant-%d", i%2)
				suffix := fmt.Sprintf("/%d/%d", wave, i)
				id := tenant + suffix
				plan, err := cache.Compile(engine.PlanKey{Tenant: tenant, App: "app", Workflow: "workflow", Revision: "v1"}, config.Graph)
				if err != nil {
					t.Error(err)
					cancel()
					return
				}
				results[i] = plan
				vars, err := workflow.NewRunPool(ctx, plan, workflow.Bootstrap{Tenant: tenant, System: engine.Fields{"query": id},
					Environment: `{"key":{"name":"token","value_type":"secret","value":"` + suffix + `"}}`},
					func(ctx context.Context, owner, cipher string) (string, error) {
						return "private/" + owner + cipher, ctx.Err()
					})
				if err != nil {
					t.Error(err)
					cancel()
					return
				}
				var reply strings.Builder
				var cursor int64
				runner := engine.Engine{RunID: id, Registry: registry, Parallelism: 2, Visible: func(_ context.Context, event engine.Event) error {
					cursor++
					if event.RunID != id || event.Sequence != cursor {
						return fmt.Errorf("foreign stream or cursor %s/%d", event.RunID, event.Sequence)
					}
					reply.WriteString(event.Chunk.Text)
					return nil
				}}
				out, err := runner.Run(ctx, plan, vars, func(_ context.Context, event engine.Event) error {
					if event.RunID != id {
						return errors.New("foreign raw event")
					}
					return nil
				})
				want := id + "-llm / " + id + "-dufu"
				if err != nil || out.Status != engine.Succeeded || out.RunID != id || out.Steps != 4 || out.Usage.Total != int64(2*len(id)) || out.Outputs["answer"] != want || reply.String() != want {
					t.Errorf("run %s: status=%s steps=%d tokens=%d reply=%q outputs=%v error=%q err=%v", id, out.Status, out.Steps, out.Usage.Total, reply.String(), out.Outputs, out.Error, err)
					cancel()
				}
			})
		}
		group.Wait()
		cancel()
		if t.Failed() {
			return
		}
		if wave == 0 {
			plans = [2]*engine.Plan{results[0], results[1]}
		}
		for i, plan := range results {
			if plan == nil || plan != plans[i%2] || plan == plans[1-i%2] {
				t.Fatalf("plan reuse violation in wave %d, run %d", wave, i)
			}
		}
	}
}
