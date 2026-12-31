package telemetry

import (
	"cmp"
	"context"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

const messageRun = "dify.message.run"

type MessageRecord struct {
	AppLog, Query string
	Scope
	ID, Conversation, Mode, Run, Source, EndUser, Account string
	AppName, WorkspaceName, Status, Error                 string
	Usage                                                 TokenUsage
	Start, End                                            time.Time
	FirstToken, Generate                                  *float64
	Inputs                                                any
	Answer                                                string
}

func (e *Enterprise) Message(ctx context.Context, scope Scope, id, trace string) {
	if e == nil || uuid.Validate(id) != nil {
		return
	}
	e.enqueue(ctx, enterpriseEvent{Name: messageRun, Tenant: scope.Tenant, App: scope.App, Trace: trace, Feedback: Feedback{Message: id}})
}

func (m MessageRecord) attributes(trace string) map[string]any {
	return map[string]any{
		"dify.tenant_id": m.Tenant, "dify.app_id": m.App, "dify.app.name": m.AppName, "dify.workspace.name": m.WorkspaceName,
		"dify.message.id": m.ID, "dify.trace_id": cmp.Or(trace, m.ID), "gen_ai.user.id": cmp.Or(m.EndUser, m.Account),
	}
}

func (e *Enterprise) message(ctx context.Context, m MessageRecord, trace string) {
	ref := "ref:message_id=" + m.ID
	attrs := m.attributes(trace)
	attrs["dify.invoke_from"], attrs["dify.message.from_source"] = m.Source, m.Source
	attrs["dify.conversation.id"], attrs["dify.conversation.mode"] = m.Conversation, m.Mode
	attrs["gen_ai.provider.name"], attrs["gen_ai.request.model"] = m.Usage.Provider, m.Usage.Model
	attrs["gen_ai.usage.input_tokens"], attrs["gen_ai.usage.output_tokens"] = m.Usage.Prompt, m.Usage.Completion
	attrs["gen_ai.usage.total_tokens"] = m.Usage.Total
	attrs["dify.message.status"], attrs["dify.message.error"] = m.Status, e.failure(m.Error, ref)
	attrs["dify.message.from_end_user_id"], attrs["dify.message.from_account_id"] = m.EndUser, m.Account
	attrs["dify.streaming"] = m.FirstToken != nil
	attrs["dify.message.time_to_first_token"], attrs["dify.message.streaming_duration"] = m.FirstToken, m.Generate
	attrs["dify.workflow.run_id"] = m.Run
	duration := m.End.Sub(m.Start).Seconds()
	attrs["dify.message.duration"] = duration
	attrs["dify.message.inputs"], attrs["dify.message.outputs"] = e.content(m.Inputs, ref), e.content(m.Answer, ref)
	e.detail(ctx, "metric_only", messageRun, m.Tenant, cmp.Or(m.EndUser, m.Account), cmp.Or(m.Run, m.ID), "", attrs)
	e.tokens(ctx, m.Scope, "message", "", m.Usage)
	provider, model := attribute.String("model_provider", m.Usage.Provider), attribute.String("model_name", m.Usage.Model)
	kind := attribute.String("type", "message")
	e.counters["dify.requests.total"].Add(ctx, 1, m.labels(provider, model, kind, attribute.String("status", m.Status), attribute.String("invoke_from", m.Source)))
	labels := m.labels(provider, model)
	e.durations["dify.message.duration"].Record(ctx, duration, labels)
	if m.FirstToken != nil {
		e.durations["dify.message.time_to_first_token"].Record(ctx, *m.FirstToken, labels)
	}
	if m.Error != "" {
		e.counters["dify.errors.total"].Add(ctx, 1, m.labels(provider, model, kind))
	}
}
