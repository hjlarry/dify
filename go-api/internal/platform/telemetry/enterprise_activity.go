package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"github.com/langgenius/dify/go-api/internal/platform/db"
)

const (
	titleRun       = "dify.generate_name.execution"
	moderationRun  = "dify.moderation.check"
	suggestionsRun = "dify.suggested_question.generation"
	retrievalRun   = "dify.dataset.retrieval"
	toolRun        = "dify.tool.execution"
)

type ChatActivity struct {
	Duration        float64
	Flagged         bool
	Count           int
	Tool            string
	Datasets, Names []string
}

type EmbeddingModel struct{ Provider, Model string }

func (a ChatActivity) valid(v enterpriseEvent) bool {
	if a.Duration < 0 || a.Count < 0 {
		return false
	}
	if v.Name == titleRun {
		return uuid.Validate(v.Conversation) == nil && (v.Message == "" || uuid.Validate(v.Message) == nil)
	}
	if v.Name == toolRun && a.Tool == "" {
		return false
	}
	for _, id := range a.Datasets {
		if uuid.Validate(id) != nil {
			return false
		}
	}
	return uuid.Validate(v.Message) == nil
}

func (e *Enterprise) activity(ctx context.Context, s Scope, kind, trace string, origin Feedback, action ChatActivity, data map[string]string) {
	e.enqueue(ctx, enterpriseEvent{Tenant: s.Tenant, App: s.App, Name: kind, Trace: trace, Feedback: origin, Chat: &action, Details: data})
}

func (e *Enterprise) Title(ctx context.Context, s Scope, user, conversation, message, prompt, name string, duration float64) {
	if e == nil {
		return
	}
	e.activity(ctx, s, titleRun, "", Feedback{Conversation: conversation, Message: message, User: user}, ChatActivity{Duration: duration}, map[string]string{"input": prompt, "output": name})
}

func (e *Enterprise) Suggestions(ctx context.Context, s Scope, message string, questions []string, duration float64) {
	if e == nil {
		return
	}
	var details map[string]string
	if e.cfg.content {
		raw, _ := json.Marshal(questions)
		details = map[string]string{"questions": string(raw)}
	}
	e.activity(ctx, s, suggestionsRun, "", Feedback{Message: message}, ChatActivity{Count: len(questions), Duration: duration}, details)
}

func (e *Enterprise) Moderation(ctx context.Context, s Scope, message, trace, query, preset string) {
	if e == nil {
		return
	}
	e.activity(ctx, s, moderationRun, trace, Feedback{Message: message}, ChatActivity{Flagged: preset != ""}, map[string]string{"query": query, "preset": preset})
}

func (e *Enterprise) Tool(ctx context.Context, s Scope, message, trace, name string, inputs json.RawMessage, output string, duration float64) {
	if e == nil {
		return
	}
	var data map[string]string
	if e.cfg.content {
		data = map[string]string{"input": string(inputs), "output": output}
	}
	e.activity(ctx, s, toolRun, trace, Feedback{Message: message}, ChatActivity{Tool: name, Duration: duration}, data)
}

type RetrievedDocument struct {
	Dataset  string `json:"dataset_id"`
	Name     string `json:"-"`
	Document string `json:"document_id"`
	Segment  string `json:"segment_id"`
	Score    any    `json:"score"`
}

func (e *Enterprise) Retrieval(ctx context.Context, s Scope, message, trace string, docs []RetrievedDocument, duration float64) {
	if e == nil {
		return
	}
	a := ChatActivity{Duration: duration, Count: len(docs), Datasets: []string{}, Names: []string{}}
	for _, d := range docs {
		if uuid.Validate(d.Dataset) == nil && !slices.Contains(a.Datasets, d.Dataset) {
			a.Datasets = append(a.Datasets, d.Dataset)
		}
		if d.Name != "" && !slices.Contains(a.Names, d.Name) {
			a.Names = append(a.Names, d.Name)
		}
	}
	var data map[string]string
	if e.cfg.content {
		raw, _ := json.Marshal(docs)
		data = map[string]string{"documents": string(raw)}
	}
	e.activity(ctx, s, retrievalRun, trace, Feedback{Message: message}, a, data)
}

func (e *Enterprise) prepareActivity(ctx context.Context, scope Scope, v enterpriseEvent) (func(context.Context), error) {
	var m MessageRecord
	if v.Message != "" {
		if e.ReadMessage == nil {
			return nil, db.ErrDelivery
		}
		var err error
		m, err = e.ReadMessage(ctx, scope, v.Message)
		if err != nil {
			return nil, err
		}
		if m.Scope != scope || m.ID != v.Message || v.Conversation != "" && v.Conversation != m.Conversation {
			return nil, ErrSourceMissing
		}
	} else {
		if e.ReadNames == nil {
			return nil, db.ErrDelivery
		}
		if _, _, err := e.ReadNames(ctx, scope); err != nil {
			return nil, err
		}
		m.Scope = scope
	}
	var models map[string]EmbeddingModel
	if v.Name == retrievalRun && len(v.Chat.Datasets) > 0 {
		if e.ReadEmbeddings == nil {
			return nil, db.ErrDelivery
		}
		var err error
		models, err = e.ReadEmbeddings(ctx, scope.Tenant, v.Chat.Datasets)
		if err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) {
		if v.Stored && e.cfg.content && !e.restore(ctx, &v) {
			e.logger.Warn("chat activity detail unavailable")
		}
		e.chatActivity(ctx, v, m, models)
	}, nil
}

func (e *Enterprise) chatActivity(ctx context.Context, v enterpriseEvent, m MessageRecord, models map[string]EmbeddingModel) {
	if v.Name == moderationRun || v.Name == suggestionsRun {
		m.ID = cmp.Or(m.AppLog, m.ID)
	}
	// Three 1.21.1 auxiliary records lack tenant and app metric dimensions.
	// Their sources have already been verified against the full owner scope.
	if v.Name == moderationRun || v.Name == suggestionsRun || v.Name == toolRun {
		m.Scope = Scope{}
	}
	traceID := cmp.Or(v.Trace, m.ID)
	attrs := m.attributes(traceID)
	ref := "ref:message_id=" + m.ID
	user := cmp.Or(m.EndUser, m.Account)
	a := v.Chat
	var labels []attribute.KeyValue
	var span string
	switch v.Name {
	case titleRun:
		ref = "ref:conversation_id=" + v.Conversation
		attrs["dify.conversation.id"] = v.Conversation
		attrs["dify.generate_name.duration"], attrs["dify.generate_name.status"] = a.Duration, "succeeded"
		attrs["dify.generate_name.inputs"], attrs["dify.generate_name.outputs"] = e.content(v.Details["input"], ref), e.content(v.Details["output"], ref)
		user = v.User
		attrs["gen_ai.user.id"] = user
		labels = []attribute.KeyValue{attribute.String("type", "generate_name")}
	case moderationRun:
		attrs["dify.moderation.flagged"], attrs["dify.moderation.action"] = a.Flagged, "direct_output"
		attrs["dify.moderation.type"], attrs["dify.moderation.categories"] = "input", "[]"
		attrs["dify.moderation.query"], attrs["dify.moderation.preset_response"] = e.content(v.Details["query"], ref), e.content(v.Details["preset"], ref)
		labels = []attribute.KeyValue{attribute.String("type", "moderation")}
	case suggestionsRun:
		status := cmp.Or(m.Status, "succeeded")
		if m.Error != "" {
			status = "failed"
		}
		attrs["gen_ai.usage.total_tokens"] = m.Usage.Total
		attrs["dify.suggested_question.status"], attrs["dify.suggested_question.error"] = status, e.failure(m.Error, ref)
		attrs["dify.suggested_question.duration"], attrs["dify.suggested_question.count"] = a.Duration, a.Count
		attrs["gen_ai.provider.name"], attrs["gen_ai.request.model"] = m.Usage.Provider, m.Usage.Model
		attrs["dify.workflow.run_id"] = m.Run
		attrs["dify.suggested_question.questions"] = e.content(v.Details["questions"], ref)
		labels = []attribute.KeyValue{attribute.String("type", "suggested_question"), attribute.String("model_provider", m.Usage.Provider), attribute.String("model_name", m.Usage.Model)}
	case toolRun:
		attrs["dify.tool.name"], attrs["dify.tool.duration"], attrs["dify.tool.status"] = a.Tool, a.Duration, "succeeded"
		attrs["dify.workflow.run_id"] = m.Run
		attrs["dify.tool.inputs"] = e.content(v.Details["input"], ref)
		attrs["dify.tool.parameters"] = attrs["dify.tool.inputs"]
		attrs["dify.tool.outputs"] = e.content(v.Details["output"], ref)
		// Never include plugin configuration or decrypted credentials.
		attrs["dify.tool.config"] = e.content("{}", ref)
		name := attribute.String("tool_name", a.Tool)
		e.durations["dify.tool.duration"].Record(ctx, a.Duration, m.labels(name))
		labels = []attribute.KeyValue{attribute.String("type", "tool"), name}
	case retrievalRun:
		traceID, span = cmp.Or(m.Run, m.ID), m.ID
		e.retrieval(ctx, v, m, attrs, models, ref)
		labels = []attribute.KeyValue{attribute.String("type", "dataset_retrieval")}
	}
	e.detail(ctx, "metric_only", v.Name, v.Tenant, user, traceID, span, attrs)
	e.counters["dify.requests.total"].Add(ctx, 1, m.labels(labels...))
}

func (e *Enterprise) retrieval(ctx context.Context, v enterpriseEvent, m MessageRecord, attrs map[string]any, models map[string]EmbeddingModel, ref string) {
	attrs["dify.retrieval.status"], attrs["dify.retrieval.duration"] = "succeeded", v.Chat.Duration
	attrs["dify.workflow.run_id"] = m.Run
	attrs["dify.retrieval.document_count"] = v.Chat.Count
	var providers, names []string
	for _, id := range v.Chat.Datasets {
		embedding := models[id]
		if p := embedding.Provider; p != "" && !slices.Contains(providers, p) {
			providers = append(providers, p)
		}
		if n := embedding.Model; n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
		e.counters["dify.dataset.retrievals.total"].Add(ctx, 1, m.labels(
			attribute.String("dataset_id", id), attribute.String("embedding_model_provider", embedding.Provider), attribute.String("embedding_model", embedding.Model),
			attribute.String("rerank_model_provider", ""), attribute.String("rerank_model", "")))
	}
	for name, values := range map[string][]string{"id": v.Chat.Datasets, "name": v.Chat.Names, "embedding_providers": providers, "embedding_models": names} {
		if values != nil {
			encoded, _ := json.Marshal(values)
			attrs["dify.dataset."+name] = string(encoded)
		}
	}
	attrs["dify.retrieval.query"] = e.content(m.Query, ref)
	attrs["dify.dataset.documents"] = e.content(v.Details["documents"], ref)
}
