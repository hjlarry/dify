package usecase

import (
	"context"
	"errors"
	"maps"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

// Generator is bound to one resolved workspace model for the lifetime of
// the request. Each invocation goes through the provider's metered path.
type Generator struct {
	Client interface {
		provider.LanguageModel
		Schema(context.Context, provider.Model) (provider.Object, error)
	}
	Model          provider.Model
	Parameters     provider.Object
	BuilderWorkers int
	Templates      interface {
		ParseTemplate(context.Context, string) (bool, error)
	}
}

func transientModelError(err error) bool {
	var e *provider.PluginError
	if errors.As(err, &e) {
		switch e.Kind {
		case "InvokeConnectionError", "InvokeServerUnavailableError", "InvokeRateLimitError":
			return true
		}
		return e.Status == 429 || e.Status == 502 || e.Status == 503 || e.Status == 504
	}
	return errors.Is(err, provider.ErrDaemon)
}

func (g Generator) invoke(ctx context.Context, params provider.Object, messages []provider.Object) (string, error) {
	delays := [...]time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}
	req := provider.LLMRequest{Model: g.Model, Messages: messages, Parameters: params}
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		started := false
		result, err := provider.Complete(ctx, g.Client, req, func(provider.Chunk) error { started = true; return nil })
		if err == nil {
			return result.Text, nil
		}
		// A partial reply may already have been charged. Never replay it
		// automatically, or retry credential, policy or settlement errors.
		if started || i == len(delays) || !transientModelError(err) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delays[i]):
		}
	}
}

func userMessage(content string) provider.Object {
	return provider.Object{"role": "user", "content": content}
}
func stageMessages(system, user string) []provider.Object {
	return []provider.Object{{"role": "system", "content": system}, userMessage(user)}
}

// JSON and schema corrections for one node share a single retry. Send only
// the failure category and detail, never an untrusted prior model reply.
func (g Generator) stage(ctx context.Context, stage string, params provider.Object, messages []provider.Object, validate func(provider.Object) *generation.Issue) (generation.Reply, *generation.Issue) {
	var failure *generation.Issue
	for range 2 {
		attempt := messages
		if failure != nil {
			attempt = append(messages[:len(messages):len(messages)], userMessage(failure.Correction(stage)))
		}
		raw, err := g.invoke(ctx, params, attempt)
		if err != nil {
			detail := "Failed to build workflow graph"
			if stage == "Planner" {
				detail = "Failed to plan workflow"
			}
			return generation.Reply{}, &generation.Issue{Code: "MODEL_ERROR", Detail: detail + ": Completion request failed."}
		}
		var out generation.Reply
		out, failure = generation.DecodeReply(stage, raw)
		if failure == nil && validate != nil {
			failure = validate(out.Data)
			if failure != nil && failure.Code == "MODEL_ERROR" {
				return generation.Reply{}, failure
			}
		}
		if failure == nil {
			return out, nil
		}
	}
	return generation.Reply{}, failure
}

func (g Generator) Plan(ctx context.Context, r generation.Request, tools string) (generation.Plan, *generation.Issue) {
	var schema provider.Object
	if _, provided := g.Parameters["max_tokens"]; !provided {
		schema, _ = g.Client.Schema(ctx, g.Model)
	}
	params := generation.PlannerParameters(g.Parameters, schema)
	messages := stageMessages(generation.PlannerSystem, r.PlannerPrompt(tools))
	// A parseable plan with invalid topology has its own single correction.
	for pass := 0; ; pass++ {
		raw, failure := g.stage(ctx, "Planner", params, messages, nil)
		if failure != nil {
			return generation.Plan{}, failure
		}
		plan, failure := raw.Plan(r.Mode)
		if failure == nil || failure.Code != "INVALID_SCHEMA" || pass != 0 {
			return plan, failure
		}
		messages = append(messages, userMessage(generation.TopologyHint))
	}
}

func (g Generator) PromptCatalogue(ctx context.Context, r generation.Request, tools []generation.Tool) string {
	if len(tools) <= generation.DirectToolLimit {
		return generation.FormatTools(tools)
	}
	params := provider.Object{}
	maps.Copy(params, g.Parameters)
	params["temperature"], params["max_tokens"] = 0.1, 256
	messages := stageMessages(generation.RouterSystem, r.RouterPrompt())
	text, err := g.invoke(ctx, params, messages)
	var answer provider.Object
	if err == nil {
		answer, _ = generation.ModelObject("Tool Router", text)
	}
	return generation.FormatTools(r.PromptTools(tools, answer))
}

// Generate drives blocking requests and SSE through the same single plan.
// Only a validated plan can trigger paid builder calls. Failure to deliver
// the plan stops generation before those calls are admitted.
func (g Generator) Generate(ctx context.Context, r generation.Request, providerName, modelMode string, tools []generation.Tool, onPlan func(provider.Object) error) (generation.Result, error) {
	catalogue := g.PromptCatalogue(ctx, r, tools)
	plan, issue := g.Plan(ctx, r, catalogue)
	if issue != nil {
		mode := r.Mode
		if plan.Mode != "" {
			mode = plan.Mode
		}
		return generation.Failed(mode, *issue), nil
	}
	if issues := plan.ToolIssues(tools); len(issues) > 0 {
		return generation.Failed(plan.Mode, issues...), nil
	}
	if onPlan != nil {
		if err := onPlan(plan.Event()); err != nil {
			return generation.Result{}, err
		}
	}
	builder := generation.NewBuilder(plan, r, providerName, g.Model.Name, modelMode, catalogue, tools)
	configs, issue := g.Build(ctx, builder)
	if issue != nil {
		return generation.Failed(plan.Mode, *issue), nil
	}
	graph := builder.Assemble(configs)
	builder.HydrateTools(graph)
	graph.Normalize(plan.Mode)
	result := generation.Result{Graph: graph, Message: plan.Description, AppName: plan.AppName, Icon: plan.Icon, Mode: &plan.Mode}
	return result.WithErrors(graph.Issues(plan.Mode, tools)...), nil
}
