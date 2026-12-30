package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Operation is deliberately closed over identifiers and execution counters.
// Prompts, variables, user identities and raw errors never enter the SDK.
type Operation struct {
	Scope
	// Durable application delivery owns these spans. System tracing is independent.
	SkipApplication                                           bool
	Mode, Origin, Workflow, Run, Message, Conversation, Trace string
	Node, NodeType                                            string
	Started                                                   time.Time
}
type Outcome struct {
	Status               string
	Input, Output, Total int64
	Finished             time.Time
}
type Span struct{ system, app trace.Span }
type parentKey struct{}
type appParent struct {
	Scope
	parent trace.SpanContext
}

func (p *Provider) Start(ctx context.Context, name string, o Operation) (context.Context, Span) {
	if p == nil {
		return ctx, Span{}
	}
	attrs := []attribute.KeyValue{
		attribute.String("dify.tenant.id", o.Tenant), attribute.String("dify.app.id", o.App),
	}
	add := func(k, v string) {
		if v != "" {
			attrs = append(attrs, attribute.String(k, v))
		}
	}
	add("dify.app.mode", o.Mode)
	add("dify.invocation.origin", o.Origin)
	add("dify.workflow.id", o.Workflow)
	add("dify.workflow.run.id", o.Run)
	add("dify.message.id", o.Message)
	add("gen_ai.conversation.id", o.Conversation)
	add("dify.trace.id", o.Trace)
	add("dify.node.id", o.Node)
	add("dify.node.type", o.NodeType)
	opts := []trace.SpanStartOption{trace.WithAttributes(attrs...)}
	if !o.Started.IsZero() {
		opts = append(opts, trace.WithTimestamp(o.Started))
	}
	var s Span
	if p.tracer != nil {
		ctx, s.system = p.tracer.Start(ctx, name, opts...)
	}
	if !o.SkipApplication && p.appTracer != nil && o.App != "" && o.Tenant != "" {
		// Never inherit a platform or different app's span as a vendor parent.
		prev, _ := ctx.Value(parentKey{}).(appParent)
		if prev.Scope != o.Scope {
			prev = appParent{Scope: o.Scope}
		}
		_, s.app = p.appTracer.Start(trace.ContextWithSpanContext(ctx, prev.parent), name, opts...)
		ctx = context.WithValue(ctx, parentKey{}, appParent{Scope: o.Scope, parent: s.app.SpanContext()})
	}
	return ctx, s
}

func (s Span) End(o Outcome) {
	for _, span := range []trace.Span{s.system, s.app} {
		if span == nil {
			continue
		}
		span.SetAttributes(attribute.String("dify.status", o.Status))
		if o.Total > 0 || o.Input > 0 || o.Output > 0 {
			span.SetAttributes(attribute.Int64("gen_ai.usage.input_tokens", o.Input), attribute.Int64("gen_ai.usage.output_tokens", o.Output), attribute.Int64("dify.usage.total_tokens", o.Total))
		}
		switch o.Status {
		case "error", "failed":
			span.SetStatus(codes.Error, "execution failed")
		}
		if o.Finished.IsZero() {
			span.End()
		} else {
			span.End(trace.WithTimestamp(o.Finished))
		}
	}
}
