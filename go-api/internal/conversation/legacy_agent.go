package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type classicAgent struct {
	service   *Service
	g         generation
	plan      domain.AgentPlan
	round     domain.AgentRound
	tools     nodes.ToolRuntime
	functions map[string]nodes.AgentFunction
	answer    *answer
	out       *domain.DirectResult
}

func (s *Service) runClassic(ctx context.Context, g generation, out *domain.DirectResult, a *answer) error {
	plan, err := g.AgentPlan(g.schema, g.mode)
	if err != nil {
		return err
	}
	round, err := s.agentRound(ctx, g, plan)
	if err != nil {
		return err
	}
	rt, err := s.Workflows.MessageTools(g.ToolExecution(), s.Store)
	if err != nil {
		return err
	}
	agent := classicAgent{service: s, g: g, plan: plan, round: round, tools: rt, functions: map[string]nodes.AgentFunction{}, answer: a, out: out}
	for _, tool := range plan.Tools {
		spec := nodes.ToolSpec{Provider: tool.Provider, ID: tool.ID, Name: tool.Name, Credential: tool.Credential, Params: tool.Parameters}
		fn, err := s.Workflows.AgentFunction(ctx, g.Owner(), rt, spec)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			continue
		} // Uninstalled or unavailable tools are omitted from the prompt.
		agent.add(fn)
	}
	if err = agent.datasets(ctx); err != nil {
		return err
	}
	for ; agent.round.Index <= plan.Rounds(); agent.round.Index++ {
		more, err := agent.step(ctx)
		if err != nil || !more {
			return err
		}
	}
	return domain.IterationError(plan.Limit)
}

func (a *classicAgent) add(fn nodes.AgentFunction) {
	name, _ := fn.Prompt["name"].(string)
	if name == "" || a.functions[name].Invoke != nil {
		return
	}
	a.functions[name] = fn
	a.round.Tools = append(a.round.Tools, fn.Prompt)
}

func (a *classicAgent) publish(ctx context.Context, v *domain.Thought) error {
	// Intermediate steps, arguments and observations are unmoderated. With
	// filtering enabled only the checked final transcript enters history.
	if a.answer.rule.HasOutput() {
		return nil
	}
	return a.service.publishThought(ctx, a.g.Turn, v, a.answer.send)
}

func (a *classicAgent) step(ctx context.Context) (bool, error) {
	req, err := a.service.agentRequest(ctx, a.g, a.plan, a.round)
	if err != nil {
		return false, err
	}
	if a.round.Index == 1 || !a.answer.rule.HasOutput() {
		a.out.Prompts = domain.SavedPrompts(a.g.mode, req.Messages)
	}
	v := domain.Thought{ID: uuid.NewString(), Message: a.g.Message, Position: a.round.Index, Labels: object{}}
	var parser domain.ReactParser
	var thought strings.Builder
	started := false
	show := func(text string) error {
		if text == "" {
			return nil
		}
		if a.plan.Function {
			return a.answer.append(ctx, text)
		}
		thought.WriteString(text)
		if a.answer.rule.HasOutput() {
			return nil
		}
		return usecase.Delta(a.g.Turn, a.answer.send, text)
	}
	result, err := provider.Complete(ctx, a.service.Workflows.Client, req, func(c provider.Chunk) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !started && (a.plan.Function || v.Position == 1) {
			started = true
			if err := a.publish(ctx, &v); err != nil {
				return err
			}
		}
		text := c.Text()
		if !a.plan.Function {
			text = parser.Feed(text)
		}
		return show(text)
	})
	if err != nil {
		return false, err
	}
	raw, err := json.Marshal(result.Usage)
	if err != nil {
		return false, err
	}
	v.Usage, err = provider.ReadUsage(raw)
	if err != nil {
		return false, err
	}
	a.out.Usage = a.out.Usage.Plus(v.Usage)
	v.Text, v.Answer = result.Text, result.Text
	var calls []domain.ToolCall
	if a.plan.Function {
		calls, err = classicCalls(result.ToolCalls)
		if err != nil {
			return false, err
		}
		// The FC runner emits just the chunks but separates rounds in the
		// stored response and the blocking result.
		if len(calls) > 0 && !a.answer.rule.HasOutput() {
			a.answer.text.WriteByte('\n')
		}
	} else {
		if err = show(parser.Finish()); err != nil {
			return false, err
		}
		v.Text = strings.TrimSpace(thought.String())
		if v.Text == "" {
			v.Text = "I am thinking about how to help you"
		}
		action := parser.Action
		if action == nil || action.Final() {
			final := ""
			if action != nil {
				final = action.Text()
			}
			v.Text, v.Answer = final, final
			if !a.answer.rule.HasOutput() {
				if err = a.service.Store.SaveThought(ctx, a.g.Turn, &v); err != nil {
					return false, err
				}
			}
			return false, a.answer.append(ctx, final)
		}
		calls = []domain.ToolCall{{Name: action.Name, Input: action.Input, Meta: object{}}}
	}
	return a.runTools(ctx, v, result, parser.Action, calls)
}
func (a *classicAgent) runTools(ctx context.Context, v domain.Thought, result provider.ModelResult, action *domain.Action, calls []domain.ToolCall) (bool, error) {
	var err error
	for _, c := range calls {
		if labels := a.functions[c.Name].Labels; len(labels) > 0 {
			v.Labels[c.Name] = labels
		}
	}
	if err = v.SetCalls(calls); err != nil {
		return false, err
	}
	if err = a.publish(ctx, &v); err != nil || len(calls) == 0 {
		return false, err
	}
	if v.Position == a.plan.Rounds() {
		return false, domain.IterationError(a.plan.Limit)
	}
	a.round.Current = append(a.round.Current, result.Assistant())
	for i := range calls {
		c := &calls[i]
		if err = a.invoke(ctx, &v, c); err != nil {
			return false, err
		}
		if a.plan.Function {
			a.round.Current = append(a.round.Current, object{"role": "tool", "name": c.Name, "tool_call_id": c.ID, "content": *c.Output})
		} else {
			v.Answer = *c.Output
			a.round.Scratch += domain.Scratchpad(v.Text, action.JSON(), v.Answer)
			a.round.Current = append(a.round.Current, object{"role": "user", "content": "Observation: " + v.Answer + "\n\ncontinue"})
		}
	}
	if err = v.SetCalls(calls); err != nil {
		return false, err
	}
	return true, a.publish(ctx, &v)
}

func classicCalls(raw []object) ([]domain.ToolCall, error) {
	calls := make([]domain.ToolCall, len(raw))
	for i, x := range raw {
		fn, _ := x["function"].(object)
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)
		if args == "" {
			args = "{}"
		}
		id, _ := x["id"].(string)
		if name == "" || id == "" || !json.Valid([]byte(args)) || strings.Contains(name, ";") {
			return nil, provider.ErrProtocol
		}
		calls[i] = domain.ToolCall{ID: id, Name: name, Input: json.RawMessage(args), Meta: object{}}
	}
	return calls, nil
}

func (a *classicAgent) invoke(ctx context.Context, v *domain.Thought, call *domain.ToolCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	start := time.Now()
	text := "there is not a tool named " + call.Name
	var failure any = text
	if fn, ok := a.functions[call.Name]; ok {
		var params any
		decoder := json.NewDecoder(bytes.NewReader(call.Input))
		decoder.UseNumber()
		if decoder.Decode(&params) != nil {
			return provider.ErrProtocol
		}
		obs, err := a.tools.InvokeFunction(ctx, fn, params)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			var node *engine.NodeError
			if errors.As(err, &node) && node.Uncertain || !errors.Is(err, provider.ErrInvalid) {
				return err
			}
			text = "Invalid tool parameters."
			failure = text
		} else {
			text, failure = obs.Text, nil
			if len(obs.Files) > 0 && !a.answer.rule.HasOutput() {
				ids, err := a.service.sendToolFiles(ctx, a.g.Turn, obs.Files, a.answer.send)
				if err != nil {
					return err
				}
				v.Files = append(v.Files, ids...)
			}
			a.service.Workflows.Telemetry.Activity(ctx, call.Name, messageOperation(&a.g.Turn, start))
			a.service.Store.Events.Tool(ctx, messageScope(a.g.Caller), a.g.Message, a.g.Trace, call.Name, call.Input, text, time.Since(start).Seconds())
		}
	}
	call.Output = &text
	call.Meta = object{"time_cost": time.Since(start).Seconds(), "error": failure}
	return nil
}

func (s *Service) sendToolFiles(ctx context.Context, t domain.Turn, files []engine.File, send usecase.Emit) ([]string, error) {
	ids, err := s.Store.AttachToolFiles(ctx, t, files)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		f := files[i]
		url, err := s.toolLink(f.RelatedID(), f.Filename)
		if err != nil {
			return nil, err
		}
		if err = usecase.Send(send, usecase.Frame(t, "message_file", object{"id": id, "belongs_to": "assistant", "url": url, "type": f.Type})); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
