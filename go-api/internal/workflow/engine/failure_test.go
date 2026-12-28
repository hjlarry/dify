package engine_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func failurePlan(t *testing.T, strategy string, delay int) *engine.Plan {
	t.Helper()
	return plan(t, fmt.Sprintf(`{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"call","data":{"type":"code","retry_config":{"retry_enabled":true,"max_retries":1,"retry_interval":%d},"error_strategy":%s,
 "default_value":[{"key":"flag","type":"boolean","value":"true"},{"key":"number","type":"number","value":"1.25"},{"key":"objects","type":"array[object]","value":"[{\"k\":1}]"},{"key":"result","type":"string","value":"offline"}]}},
 {"id":"normal","data":{"type":"end"}},{"id":"error","data":{"type":"end"}}],
 "edges":[{"id":"0","source":"s","target":"call"},{"id":"1","source":"call","target":"normal","sourceHandle":"source"}%s]}`,
		delay, strategy, map[bool]string{true: `,{"id":"2","source":"call","target":"error","sourceHandle":"fail-branch"}`}[strategy == `"fail-branch"`]))
}

func TestFailureStrategiesAndRetries(t *testing.T) {
	for _, tc := range []struct {
		name, strategy string
		fail           int
		status         engine.Status
		end, value     string
	}{
		{"first attempt", `"fail-branch"`, 0, engine.Succeeded, "normal", "ok"},
		{"second attempt", "null", 1, engine.PartialSucceeded, "normal", "ok"},
		{"exhaustion", "null", 2, engine.Failed, "", ""},
		{"error branch", `"fail-branch"`, 2, engine.PartialSucceeded, "error", ""},
		{"default", `"default-value"`, 2, engine.PartialSucceeded, "normal", "offline"},
		{"uncertain effect", `"default-value"`, -1, engine.Failed, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := failurePlan(t, tc.strategy, 1)
			raised := &engine.NodeError{Type: "CodeNodeError", Message: "offline service", Uncertain: tc.fail < 0}
			pool := engine.NewPool()
			var attempts []engine.Invocation
			code := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
				attempts = append(attempts, in)
				if _, ok := in.Variables.Get(engine.Selector{"call", "result"}); ok {
					t.Error("failed output became visible")
				}
				out := engine.Result{Usage: engine.Usage{Prompt: 3, Completion: 1}, Inputs: engine.Fields{"q": "original"}, Outputs: engine.Fields{"result": "ok"}}
				if in.Attempt <= tc.fail || tc.fail < 0 {
					return out, raised
				}
				return out, nil
			}
			var path string
			end := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
				path = in.Node.ID
				return engine.Result{Outputs: in.Variables.ByPrefix("call")}, nil
			}
			reg := engine.Registry{key("start"): passthrough, key("code"): code, key("end"): end}
			var start, retry, terminal, exceptions int
			var ts engine.EventKind
			out, err := (engine.Engine{Registry: reg}).Run(t.Context(), p, pool, func(_ context.Context, e engine.Event) error {
				if e.Terminal() {
					terminal++
					ts = e.Kind
				}
				if e.NodeID != "call" {
					return nil
				}
				switch e.Kind {
				case engine.NodeRunStarted:
					start++
				case engine.NodeRunRetry:
					retry++
					if e.RetryIndex != 1 || e.ErrorType != raised.Type || e.Error != raised.Message || e.Status != engine.Failed {
						t.Error(e)
					}
				case engine.NodeRunException:
					exceptions++
					if e.ErrorType != "" || e.Error != raised.Message || e.Result.Inputs["q"] != "original" || e.RetryIndex != 1 || e.Status != engine.Exception {
						t.Error(e)
					}
				}
				return nil
			})
			wantAttempts := 1
			if tc.fail > 0 {
				wantAttempts = 2
			}
			if terminal != 1 || start != 1 || retry != wantAttempts-1 || len(attempts) != wantAttempts || path != tc.end || out.Status != tc.status || out.Usage.Total != int64(4*wantAttempts) || out.Exceptions != max(-tc.fail, tc.fail) {
				t.Fatal(out, err, len(attempts), start, terminal, retry, path)
			}
			for i, in := range attempts {
				if in.ID == "" || in.ID != attempts[0].ID || in.Attempt != i+1 {
					t.Fatal("wrong invocation", in.ID, in.Attempt)
				}
			}
			if tc.status == engine.Failed {
				if !errors.Is(err, raised) || ts != engine.GraphRunFailed || len(pool.ByPrefix("call")) != 0 {
					t.Fatal(out, err)
				}
				return
			}
			if err != nil || (tc.status == engine.PartialSucceeded) != (ts == engine.GraphRunPartialSucceeded) {
				t.Fatal(out, err)
			}
			if tc.value != "" && out.Outputs["result"] != tc.value {
				t.Error(out)
			}
			if tc.fail == 2 {
				if exceptions != 1 || out.Outputs["error_type"] != raised.Type || out.Outputs["error_message"] != raised.Message {
					t.Fatal(out, exceptions)
				}
				if tc.end == "normal" && (out.Outputs["flag"] != true || out.Outputs["number"] != 1.25 || out.Outputs["objects"].([]any)[0].(engine.Fields)["k"] != int64(1)) {
					t.Fatal(out)
				}
				if tc.end == "error" && len(out.Outputs) != 2 {
					t.Fatal(out)
				}
			}
		})
	}
}

func TestRetryWaitReleasesCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"first","data":{"type":"code","retry_config":{"retry_enabled":true,"max_retries":1,"retry_interval":30000}}},{"id":"other","data":{"type":"code"}}],"edges":[{"source":"s","target":"first"},{"source":"s","target":"other"}]}`)
		var order []string
		started := time.Now()
		code := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			order = append(order, in.Node.ID)
			if in.Node.ID == "first" && in.Attempt == 1 {
				return engine.Result{}, errors.New("retry")
			}
			if (in.Node.ID == "other" && time.Since(started) != 0) || (in.Attempt == 2 && time.Since(started) != 30*time.Second) {
				t.Error("wrong dispatch time", in.Node.ID, time.Since(started))
			}
			return engine.Result{}, nil
		}
		out, err := (engine.Engine{Parallelism: 1, Registry: engine.Registry{key("start"): passthrough, key("code"): code}}).Run(t.Context(), p, nil, nil)
		if err != nil || out.Status != engine.PartialSucceeded || out.TotalSteps != 4 || out.Steps != 4 || !slices.Equal(order, []string{"first", "other", "first"}) {
			t.Fatal(err, out, order)
		}
	})
}

func TestMalformedFailureConfig(t *testing.T) {
	for _, cfg := range []string{`"retry_config":{"retry_enabled":true,"retry_interval":-1}`, `"default_value":[{"key":"out","type":"array[number]","value":"[1, \"2\"]"}]`, `"error_strategy":"ignore"`} {
		if _, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"c","data":{"type":"code",`+cfg+`}}]}`), ""); err == nil {
			t.Errorf("accepted %s", cfg)
		}
	}
}
