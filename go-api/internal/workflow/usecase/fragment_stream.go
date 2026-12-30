package usecase

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
)

type FragmentError struct {
	Message    string
	Repairable bool
}

func (e *FragmentError) Error() string { return e.Message }

type FragmentLookup func(context.Context, string, provider.Object) any

type fragmentRun struct {
	*fragment.Session
	model                                     fragment.Model
	messages                                  []provider.Object
	emit                                      func(provider.Object) error
	lookup                                    FragmentLookup
	seen                                      map[[2]string]bool
	calls, lookups, repeats, rounds, attempts int
	needsRepair                               bool
}

type modelCall struct{ id, name, args string }
type emittedCall struct {
	modelCall
	count int
}

func asCall(raw provider.Object) modelCall {
	fn, _ := raw["function"].(provider.Object)
	id, _ := raw["id"].(string)
	name, _ := fn["name"].(string)
	args, _ := fn["arguments"].(string)
	return modelCall{id, name, args}
}

type fragmentRound struct {
	*fragmentRun
	open             bool
	emitted          []emittedCall
	issue            string
	started, sampled time.Time
	updates          int
}

func (r *fragmentRun) sendPlan(plan fragment.Plan, final bool) error {
	event := "plan"
	if final {
		event = "result"
	}
	if plan.Changes != nil {
		plan.Operations = []fragment.Operation{}
	}
	return r.emit(provider.Object{"event": event, "plan": plan, "provider": r.model.Provider, "model": r.model.Name})
}

func (r *fragmentRound) progress(chunk provider.Chunk) error {
	message := chunk.Delta.Message
	calls, _ := message["tool_calls"].([]any)
	content := false
	switch v := message["content"].(type) {
	case string:
		content = v != ""
	case []any:
		content = len(v) > 0
	}
	if content || len(calls) > 0 {
		r.updates++
	}
	tokens := fragment.Integer(chunk.Delta.Usage["completion_tokens"])
	now := time.Now()
	if r.updates == 0 && tokens <= 0 || !r.sampled.IsZero() && now.Sub(r.sampled) < 150*time.Millisecond && chunk.Delta.FinishReason == "" {
		return nil
	}
	var rate any
	if elapsed := now.Sub(r.started).Seconds(); tokens > 0 && elapsed > 0 {
		rate = math.RoundToEven(float64(tokens)/elapsed*10) / 10
	}
	event := provider.Object{"event": "generation_progress", "updates": r.updates, "tokens_per_second": rate}
	r.sampled = now
	r.updates = 0
	return r.emit(event)
}

// Consume only a contiguous prefix of complete edit calls. A later
// snapshot changing an already emitted call is rejected at round end.
func (r *fragmentRound) observe(chunk provider.Chunk, calls []provider.Object) error {
	if err := r.progress(chunk); err != nil {
		return err
	}
	for r.issue == "" && len(r.emitted) < len(calls) {
		call := asCall(calls[len(r.emitted)])
		if !fragment.EditTool(call.name) || !strings.HasSuffix(strings.TrimSpace(call.args), "}") {
			break
		}
		group, err := fragment.Operations(call.name, call.args)
		if err != nil {
			break
		}
		if r.Count()+len(group) > fragment.MaxOperations {
			return &FragmentError{Message: fmt.Sprintf("The edit exceeds the %d operation limit.", fragment.MaxOperations)}
		}
		plan, outline, err := r.Accept(group)
		if err != nil {
			r.issue = err.Error()
			break
		}
		r.emitted = append(r.emitted, emittedCall{call, r.Count()})
		r.needsRepair = false
		if len(outline) > 0 {
			if err := r.emit(provider.Object{"event": "outline", "steps": outline}); err != nil {
				return err
			}
		}
		if err := r.sendPlan(plan, false); err != nil {
			return err
		}
	}
	return nil
}
