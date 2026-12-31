package telemetry

import (
	"context"
	"encoding/hex"
	"encoding/json"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

func (e *Enterprise) instruments() error {
	m := e.meter.Meter("dify.enterprise")
	e.counters = map[string]metric.Int64Counter{}
	for name, unit := range map[string]string{
		"dify.app.created.total": "{app}", "dify.app.updated.total": "{app}", "dify.app.deleted.total": "{app}",
		"dify.feedback.total": "{feedback}", "dify.tokens.total": "{token}", "dify.tokens.input": "{token}", "dify.tokens.output": "{token}",
		"dify.dataset.retrievals.total": "{retrieval}", "dify.requests.total": "{request}", "dify.errors.total": "{error}",
	} {
		c, err := m.Int64Counter(name, metric.WithUnit(unit))
		if err != nil {
			return err
		}
		e.counters[name] = c
	}
	e.durations = map[string]metric.Float64Histogram{}
	for _, name := range []string{"dify.workflow.duration", "dify.node.duration", "dify.message.duration", "dify.message.time_to_first_token", "dify.prompt_generation.duration", "dify.tool.duration"} {
		h, err := m.Float64Histogram(name, metric.WithUnit("s"))
		if err != nil {
			return err
		}
		e.durations[name] = h
	}
	return nil
}

// Use exactly the same label set for all token counts so queries can
// distinguish the workflow aggregate from the individual model calls.
type TokenUsage struct {
	Total              int64
	Prompt, Completion *int64
	Model, Provider    string
}

func (s Scope) labels(extra ...attribute.KeyValue) metric.MeasurementOption {
	return metric.WithAttributes(append(extra, attribute.String("tenant_id", s.Tenant), attribute.String("app_id", s.App))...)
}

func (e *Enterprise) tokens(ctx context.Context, scope Scope, operation, node string, u TokenUsage) {
	labels := scope.labels(attribute.String("operation_type", operation), attribute.String("node_type", node), attribute.String("model_name", u.Model), attribute.String("model_provider", u.Provider))
	e.counters["dify.tokens.total"].Add(ctx, u.Total, labels)
	if u.Prompt != nil && *u.Prompt > 0 {
		e.counters["dify.tokens.input"].Add(ctx, *u.Prompt, labels)
	}
	if u.Completion != nil && *u.Completion > 0 {
		e.counters["dify.tokens.output"].Add(ctx, *u.Completion, labels)
	}
}

func (e *Enterprise) content(v any, ref string) any {
	if !e.cfg.content {
		return ref
	}
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return s
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return string(data)
}

func (e *Enterprise) failure(text, ref string) any {
	if text == "" {
		return ""
	}
	return e.content(text, ref)
}

func (e *Enterprise) detail(ctx context.Context, signal, name, tenant, user, traceID, spanID string, attrs map[string]any) {
	log := e.logger.With("tenant_id", tenant)
	if user != "" {
		log = log.With("user_id", user)
	}
	if id, err := uuid.Parse(traceID); err == nil {
		log = log.With("trace_id", hex.EncodeToString(id[:]))
	}
	if id, err := executionSpanID(spanID); err == nil {
		log = log.With("span_id", id.String())
	}
	attrs["dify.event.name"] = name
	attrs["dify.event.signal"] = signal
	log.InfoContext(ctx, "telemetry."+signal, "attributes", attrs)
}
