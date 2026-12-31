package telemetry

import (
	"cmp"
	"context"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/langgenius/dify/go-api/internal/platform/traceid"
)

// Operation is deliberately closed over identifiers and execution counters.
// Prompts, variables, user identities and raw errors never enter the SDK.
type Operation struct {
	Scope
	// Durable application delivery owns these spans. System tracing is independent.
	SkipApplication                                           bool
	Mode, Origin, Workflow, Run, Message, Conversation, Trace string
	Node, NodeType, Execution                                 string
	Started                                                   time.Time
}
type Outcome struct {
	Status               string
	Input, Output, Total int64
	Finished             time.Time
}
type Span struct{ system, app, message trace.Span }
type parentKey struct{}
type appParent struct {
	Scope
	parent trace.SpanContext
}

func (p *Provider) Start(ctx context.Context, name string, o Operation) (context.Context, Span) {
	return p.start(ctx, name, o, false)
}

// Activity attaches a completed, provider-only operation to a message.
// The originating request may already have ended.
func (p *Provider) Activity(ctx context.Context, name string, o Operation) {
	if p == nil || p.appTracer == nil || o.SkipApplication {
		return
	}
	_, s := p.start(ctx, name, o, true)
	s.End(Outcome{Status: "succeeded"})
}

func (p *Provider) start(ctx context.Context, name string, o Operation, auxiliary bool) (context.Context, Span) {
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
	add("dify.node.execution.id", o.Execution)
	opts := []trace.SpanStartOption{trace.WithAttributes(attrs...)}
	if !o.Started.IsZero() {
		opts = append(opts, trace.WithTimestamp(o.Started))
	}
	var s Span
	if !auxiliary && p.tracer != nil {
		ctx, s.system = p.tracer.Start(ctx, name, opts...)
	}
	if !o.SkipApplication && p.appTracer != nil && o.App != "" && o.Tenant != "" {
		// Never inherit a platform or different app's span as a vendor parent.
		prev, _ := ctx.Value(parentKey{}).(appParent)
		if prev.Scope != o.Scope {
			prev = appParent{Scope: o.Scope}
		}
		s.app, s.message = p.startApplication(ctx, name, o, auxiliary, prev.parent, opts)
		ctx = context.WithValue(ctx, parentKey{}, appParent{Scope: o.Scope, parent: s.app.SpanContext()})
	}
	return ctx, s
}

// A message, a resumed workflow and a late tool event can each be recorded
// in a different process. Join them using persistent record IDs.
func (p *Provider) startApplication(ctx context.Context, name string, o Operation, auxiliary bool, parent trace.SpanContext, opts []trace.SpanStartOption) (trace.Span, trace.Span) {
	var message trace.Span
	record := o.Execution
	switch {
	case auxiliary:
		parent = trace.SpanContext{}
		record = "event:" + uuid.NewString()
	case name == "chat.generate" && o.Message != "":
		name, record = "message", o.Message
		parent = trace.SpanContext{}
	case name == "workflow.run" && o.Run != "":
		name, record = "workflow", o.Run
		parent = trace.SpanContext{}
	}
	if record == "" {
		record = uuid.NewString()
	}
	ids := executionIDs{trace: traceid.Trace(cmp.Or(o.Trace, o.Message, o.Run, record)), span: traceid.Span(record)}
	if auxiliary && o.Message != "" {
		parent = trace.NewSpanContext(trace.SpanContextConfig{TraceID: ids.trace, SpanID: traceid.Span(o.Message), TraceFlags: trace.FlagsSampled})
	} else if name == "workflow" && o.Message != "" {
		root := executionIDs{trace: ids.trace, span: traceid.Span(o.Message)}
		_, message = p.appTracer.Start(trace.ContextWithSpanContext(context.WithValue(ctx, executionGenerator{}, root), parent), "message", opts...)
		parent = message.SpanContext()
	}
	_, span := p.appTracer.Start(trace.ContextWithSpanContext(context.WithValue(ctx, executionGenerator{}, ids), parent), name, opts...)
	return span, message
}

func (s Span) End(o Outcome) {
	endSpan(s.system, o)
	endSpan(s.app, o)
	// Only the workflow carries usage under a Chatflow message.
	endSpan(s.message, Outcome{Status: o.Status, Finished: o.Finished})
}

func endSpan(span trace.Span, o Outcome) {
	if span == nil {
		return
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
