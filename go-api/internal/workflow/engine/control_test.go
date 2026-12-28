package engine_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestStopAndExecutionLimits(t *testing.T) {
	for _, mode := range []string{"step limit", "stop active", "stop queued", "time active", "stop retry", "time retry", "stop at retry dispatch", "time sink", "caller deadline"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				if mode == "caller deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Second)
					defer stop()
				}
				started := time.Now()
				var active, calls, ends atomic.Int32
				p := failurePlan(t, "null", 30000)
				var expected error = context.Canceled
				if strings.HasPrefix(mode, "time") || mode == "caller deadline" {
					expected = context.DeadlineExceeded
				}
				ready := make(chan struct{})
				if mode == "stop active" || mode == "stop retry" {
					go func() {
						select {
						case <-ctx.Done():
							return
						case <-ready:
						}
						time.Sleep(time.Second)
						cancel(engine.Stop(mode))
					}()
				}
				code := func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
					active.Add(1)
					defer active.Add(-1)
					if calls.Add(1) != 1 {
						t.Error("call after stop")
						return engine.Result{}, nil
					}
					close(ready)
					switch mode {
					case "stop active", "time active", "caller deadline":
						<-ctx.Done()
						return engine.Result{}, ctx.Err()
					case "stop retry", "time retry", "stop at retry dispatch":
						return engine.Result{}, errors.New("retry")
					case "time sink":
						err := emit(engine.Chunk{Selector: engine.Selector{"call", "text"}, Text: "busy"})
						return engine.Result{}, err
					}
					return engine.Result{Outputs: engine.Fields{"value": "ok"}}, nil
				}
				end := func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
					ends.Add(1)
					return engine.Result{}, nil
				}
				e := engine.Engine{Registry: engine.Registry{key("start"): passthrough, key("code"): code, key("end"): end}}
				if mode == "step limit" {
					e.MaxSteps = 1
				}
				if strings.HasPrefix(mode, "time") {
					e.MaxTime = time.Second
				}
				var retry, terminals, frames int
				var reason string
				out, err := e.Run(ctx, p, nil, func(sinkCtx context.Context, event engine.Event) error {
					switch event.Kind {
					case engine.NodeRunSucceeded:
						if mode == "stop queued" && event.NodeID == "s" {
							cancel(engine.Stop(mode))
						}
					case engine.NodeRunRetry:
						retry++
						if mode == "stop at retry dispatch" {
							cancel(engine.Stop(mode))
						}
					case engine.NodeRunStreamChunk:
						<-sinkCtx.Done()
						return sinkCtx.Err()
					case engine.FrameFinished:
						frames++
						if active.Load() != 0 || event.Status != engine.Aborted {
							t.Error(event.Status)
						}
					}
					if event.Terminal() {
						terminals++
						reason = event.Reason
						if event.Kind != engine.GraphRunAborted || event.Outcome.Status != engine.Aborted || frames != 1 {
							t.Error("bad terminal", event.Kind)
						}
					}
					return nil
				})
				if !errors.Is(err, expected) || out.Error != reason || terminals != 1 || frames != 1 || out.Status != engine.Aborted || active.Load() != 0 || ends.Load() != 0 {
					t.Fatal(out, err, calls.Load(), ends.Load(), terminals, reason)
				}
				if mode == "stop queued" {
					if calls.Load() != 0 || out.Steps != 1 {
						t.Fatal(out, calls.Load())
					}
				} else if calls.Load() != 1 || out.Steps != 2 {
					t.Fatal(out, calls.Load())
				}
				switch mode {
				case "stop at retry dispatch":
					if retry != 1 || time.Since(started) != 30*time.Second {
						t.Error(retry, time.Since(started))
					}
				case "step limit":
					if reason != "Aborted: Maximum execution steps exceeded: 2 > 1" {
						t.Error(reason)
					}
				default:
					if retry != 0 || time.Since(started) > time.Second {
						t.Fatal(retry, time.Since(started))
					}
					if strings.HasPrefix(mode, "time") && reason != "Aborted: Maximum execution time exceeded: 1.00s > 1s" {
						t.Error(reason)
					}
					if strings.HasPrefix(mode, "stop") && reason != "Aborted: "+mode {
						t.Error(reason)
					}
				}
			})
		})
	}
}

func TestStepLimitBoundsFanout(t *testing.T) {
	p := parallelPlan(t, 48)
	var starts, ends atomic.Int32
	code := func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
		starts.Add(1)
		return engine.Result{}, nil
	}
	end := func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
		ends.Add(1)
		return engine.Result{}, nil
	}
	e := engine.Engine{Parallelism: 48, MaxSteps: 1, Registry: engine.Registry{key("start"): passthrough, key("code"): code, key("end"): end}}
	out, err := e.Run(t.Context(), p, nil, nil)
	if !errors.Is(err, context.Canceled) || out.Status != engine.Aborted || out.Steps != 2 || starts.Load() != 1 || ends.Load() != 0 {
		t.Fatal(out, err, starts.Load(), ends.Load())
	}
}
