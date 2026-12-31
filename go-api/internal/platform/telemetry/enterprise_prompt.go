package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
)

const promptRun = "dify.prompt_generation.execution"

type PromptGeneration struct {
	Operation string
	Usage     TokenUsage
	Duration  float64
	Failed    bool
}

func (p PromptGeneration) valid() bool {
	switch p.Operation {
	case "rule_generate", "code_generate", "structured_output", "instruction_modify":
		return p.Duration >= 0 && p.Usage.Total >= 0
	}
	return false
}

func (e *Enterprise) Prompt(ctx context.Context, scope Scope, p PromptGeneration, instruction, result, failure string) {
	if e == nil {
		return
	}
	p.Failed = failure != ""
	v := enterpriseEvent{Tenant: scope.Tenant, App: scope.App, Name: promptRun, Prompt: &p}
	if e.cfg.content {
		v.Details = map[string]string{"instruction": instruction, "output": result, "error": failure}
	}
	e.enqueue(ctx, v)
}

func (e *Enterprise) prompt(ctx context.Context, v enterpriseEvent, app, workspace string) {
	if v.Stored && e.cfg.content && !e.restore(ctx, &v) {
		e.logger.Warn("prompt content unavailable")
	}
	p := v.Prompt
	scope := Scope{Tenant: v.Tenant, App: v.App}
	u := p.Usage
	// The editor event is emitted outside a traced application request in 1.21.1.
	const ref = "ref:trace_id=None"
	status := "succeeded"
	var failure any
	if p.Failed {
		status = "failed"
		failure = e.content(v.Details["error"], ref)
	}
	e.detail(ctx, "metric_only", v.Name, v.Tenant, v.User, v.Trace, "", map[string]any{
		"dify.tenant_id": v.Tenant, "dify.app_id": v.App, "dify.app.name": app, "dify.workspace.name": workspace,
		"dify.trace_id": v.Trace, "gen_ai.user.id": v.User, "dify.prompt_generation.operation_type": p.Operation,
		"gen_ai.provider.name": u.Provider, "gen_ai.request.model": u.Model,
		"gen_ai.usage.input_tokens": u.Prompt, "gen_ai.usage.output_tokens": u.Completion, "gen_ai.usage.total_tokens": u.Total,
		"dify.prompt_generation.duration": p.Duration, "dify.prompt_generation.status": status, "dify.prompt_generation.error": failure,
		"dify.prompt_generation.instruction": e.content(v.Details["instruction"], ref), "dify.prompt_generation.output": e.content(v.Details["output"], ref),
	})
	e.tokens(ctx, scope, p.Operation, "", u)
	op, provider, model := attribute.String("operation_type", p.Operation), attribute.String("model_provider", u.Provider), attribute.String("model_name", u.Model)
	kind, outcome := attribute.String("type", "prompt_generation"), attribute.String("status", status)
	e.counters["dify.requests.total"].Add(ctx, 1, scope.labels(op, provider, model, kind, outcome))
	e.durations["dify.prompt_generation.duration"].Record(ctx, p.Duration, scope.labels(op, provider, model, outcome))
	if p.Failed {
		e.counters["dify.errors.total"].Add(ctx, 1, scope.labels(op, provider, model, kind))
	}
}
