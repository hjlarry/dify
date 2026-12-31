package usecase

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
)

const (
	maxFragmentLookups = 32
	discoveryRounds    = 16
	finishRounds       = 4
)

func (r *fragmentRun) discoveryOpen() bool {
	return r.calls < maxFragmentLookups && r.lookups < discoveryRounds && r.repeats < 2 && r.rounds <= discoveryRounds+r.Count()
}

// EditCanvas runs the native tool loop for one request. The provider
// stream and its callback run synchronously so a disconnected reader
// stops both the current completion and any follow-up invocations.
func (g Generator) EditCanvas(ctx context.Context, request fragment.Request, s *fragment.Session, model fragment.Model, lookup FragmentLookup, emit func(provider.Object) error) error {
	defer s.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	schema, err := g.Client.Schema(ctx, g.Model)
	if err != nil {
		schema = nil
	}
	parameters := fragment.ReasoningParameters(schema, request.Effort)
	r := &fragmentRun{Session: s, model: model, messages: s.InitialMessages(request, model), lookup: lookup, emit: emit, seen: map[[2]string]bool{}}
	all, edits := fragment.Tools(true), fragment.Tools(false)
	for r.rounds < discoveryRounds+finishRounds+r.Count() {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.rounds++
		round := fragmentRound{fragmentRun: r, open: r.discoveryOpen(), started: time.Now()}
		tools := edits
		if round.open {
			tools = all
		}
		req := provider.LLMRequest{Model: g.Model, Messages: slices.Clone(r.messages), Parameters: maps.Clone(parameters), Tools: tools, Stream: true}
		result, err := provider.StreamCalls(ctx, g.Client, req, round.observe)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch result.FinishReason {
		case "", "length", "content_filter":
			return &FragmentError{Message: "The workspace model stream ended before completing the edit."}
		}
		if len(result.ToolCalls) == 0 {
			r.attempts++
			if r.attempts > 2 {
				return &FragmentError{Message: "The workspace model did not call final_result."}
			}
			r.user("Use native calls only. Finish with final_result if done.")
			continue
		}
		done, err := round.finish(ctx, result)
		if err != nil || done {
			return err
		}
	}
	return &FragmentError{Message: "Generation did not finish within the request limit. Retry with the current draft.", Repairable: true}
}

func (r *fragmentRun) user(content string) {
	r.messages = append(r.messages, provider.Object{"role": "user", "content": content})
}

func (r *fragmentRound) finish(ctx context.Context, result provider.ModelResult) (bool, error) {
	r.messages = append(r.messages, result.Assistant())
	if len(r.emitted) > 0 {
		clear(r.seen)
		r.repeats = 0
	}
	queried, novel := false, false
	for i, raw := range result.ToolCalls {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		call := asCall(raw)
		if call.args == "" {
			call.args = "{}"
		}
		var reply any
		switch {
		case i < len(r.emitted):
			original := r.emitted[i]
			if original.name != call.name || strings.TrimSpace(original.args) != strings.TrimSpace(call.args) {
				return false, &FragmentError{Message: "A streamed operation changed after it was emitted."}
			}
			reply = provider.Object{"accepted": original.count}
		case fragment.EditTool(call.name):
			r.needsRepair = true
			if r.issue == "" {
				if _, err := fragment.Operations(call.name, call.args); err != nil {
					r.issue = err.Error()
				} else {
					r.issue = "Call editing tools separately from lookups."
				}
			}
			reply = provider.Object{"error": r.issue, "accepted_count": r.Count(), "retry": "Re-emit only unaccepted operations."}
		case call.name == "final_result":
			var final fragment.Plan
			var err error
			if len(result.ToolCalls) != len(r.emitted)+1 || i != len(r.emitted) {
				err = errtext.New("Call final_result alone or after accepted operations only.")
			} else {
				final, err = r.Finish(call.args, r.needsRepair)
			}
			if err == nil {
				return true, r.sendPlan(final, true)
			}
			if r.issue == "" {
				r.issue = err.Error()
			}
			reply = provider.Object{"error": r.issue}
		case !r.open || r.calls >= maxFragmentLookups:
			queried = true
			reply = provider.Object{"error": fragment.LookupGuidance()}
		default:
			queried = true
			r.calls++
			query := [2]string{call.name, strings.TrimSpace(call.args)}
			novel = novel || !r.seen[query]
			r.seen[query] = true
			var err error
			reply, err = r.discover(ctx, call)
			if err != nil {
				return false, err
			}
		}
		r.messages = append(r.messages, provider.Object{"role": "tool", "tool_call_id": call.id, "content": fragment.MessageText(reply)})
	}
	if queried {
		r.lookups++
		if novel {
			r.repeats = 0
		} else {
			r.repeats++
		}
		if !r.open {
			if r.issue == "" {
				r.issue = "Repeated lookups after discovery paused. Retry with the current draft."
			}
		} else if r.calls >= maxFragmentLookups || r.lookups >= discoveryRounds || r.repeats >= 2 || r.rounds >= discoveryRounds+r.Count() {
			r.user(fragment.LookupGuidance())
		}
	}
	if r.issue != "" {
		r.attempts++
		if r.attempts > 2 {
			return false, &FragmentError{Message: fmt.Sprintf("%.1000s", r.issue), Repairable: true}
		}
	}
	return false, nil
}

func (r *fragmentRound) discover(ctx context.Context, call modelCall) (any, error) {
	if !fragment.LookupTool(call.name) {
		return provider.Object{"error": "Unknown tool. Use the declared tools only."}, nil
	}
	if err := r.emit(provider.Object{"event": "tool_started", "tool": call.name, "sequence": r.calls}); err != nil {
		return nil, err
	}
	started := time.Now()
	args, err := fragment.Arguments(call.name, call.args)
	var result any
	if err != nil {
		result = provider.Object{"error": "Invalid tool arguments. Check the declared parameters."}
	} else if local, ok := r.Lookup(call.name, args); ok {
		result = local
	} else {
		result = r.lookup(ctx, call.name, args)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	obj, _ := result.(provider.Object)
	_, failed := obj["error"]
	ok := !failed && (call.name != "read_file" || result != fragment.FileUnavailable) && (call.name != "write_file" || result == fragment.FileSaved)
	elapsed := int64(math.RoundToEven(float64(time.Since(started)) / float64(time.Millisecond)))
	err = r.emit(provider.Object{"event": "tool_finished", "sequence": r.calls, "elapsed_ms": elapsed, "success": ok})
	return result, err
}
