package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/trace"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

type Enterprise struct {
	ReadEmbeddings func(context.Context, string, []string) (map[string]EmbeddingModel, error)
	ReadNames      func(context.Context, Scope) (app, workspace string, err error)
	ReadMessage    func(context.Context, Scope, string) (MessageRecord, error)
	ReadWorkflow   func(context.Context, Scope, string, bool) (WorkflowRecord, error)
	cfg            enterpriseSettings
	queue          db.DeliveryQueue
	prefix         string
	objects        blob.Store
	logger         *slog.Logger
	meter          *sdk.MeterProvider
	traces         *trace.TracerProvider
	counters       map[string]metric.Int64Counter
	durations      map[string]metric.Float64Histogram
}

const (
	AppCreated      = "dify.app.created"
	AppUpdated      = "dify.app.updated"
	AppDeleted      = "dify.app.deleted"
	feedbackCreated = "dify.feedback.created"
)

type Feedback struct {
	Conversation string  `json:"conversation_id,omitempty"`
	Message      string  `json:"message_id,omitempty"`
	User         string  `json:"user_id,omitempty"`
	Source       string  `json:"from_source,omitempty"`
	Rating       string  `json:"rating,omitempty"`
	Content      *string `json:"content,omitempty"`
}

type enterpriseEvent struct {
	Chat      *ChatActivity     `json:"activity,omitempty"`
	Prompt    *PromptGeneration `json:"prompt,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	Execution string            `json:"execution_id,omitempty"`
	Trace     string            `json:"trace_id,omitempty"`
	Retries   int               `json:"retries,omitempty"`
	ID        string            `json:"event_id"`
	Name      string            `json:"case"`
	Tenant    string            `json:"tenant_id"`
	App       string            `json:"app_id"`
	Mode      string            `json:"mode,omitempty"`
	Stored    bool              `json:"stored,omitempty"`
	Feedback
}

func NewEnterprise(ctx context.Context, edition, prefix string, cache *redis.Client, objects blob.Store, worker bool, logger *slog.Logger) *Enterprise {
	cfg, err := enterpriseConfig(edition)
	if err != nil {
		logger.Warn("invalid enterprise telemetry settings")
	}
	if cfg == nil {
		return nil
	}
	if prefix != "" {
		prefix += ":"
	}
	e := &Enterprise{cfg: *cfg, queue: db.DeliveryQueue{Cache: cache, Prefix: prefix + "go:enterprise_telemetry"}, prefix: prefix, objects: objects, logger: logger}
	if worker {
		e.meter, err = cfg.meter(ctx)
		if err != nil {
			logger.Warn("enterprise metrics unavailable")
			return nil
		}
		e.traces, err = cfg.traces(ctx)
		if err != nil {
			e.Close()
			logger.Warn("enterprise spans unavailable")
			return nil
		}
		if err = e.instruments(); err != nil {
			e.Close()
			logger.Warn("enterprise metric instruments unavailable")
			return nil
		}
	}
	return e
}

func (e *Enterprise) Close() {
	if e == nil || e.meter == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e.traces != nil {
		if err := e.traces.Shutdown(ctx); err != nil {
			e.logger.Warn("enterprise trace shutdown incomplete")
		}
	}
	if err := e.meter.Shutdown(ctx); err != nil {
		e.logger.Warn("enterprise metric shutdown incomplete")
	}
}

func (e *Enterprise) App(ctx context.Context, name, tenant, app, mode string) {
	if e == nil {
		return
	}
	e.enqueue(ctx, enterpriseEvent{Name: name, Tenant: tenant, App: app, Mode: mode})
}

func (e *Enterprise) Feedback(ctx context.Context, tenant, app string, f Feedback) {
	if e == nil {
		return
	}
	e.enqueue(ctx, enterpriseEvent{Name: feedbackCreated, Tenant: tenant, App: app, Feedback: f})
}

func (v enterpriseEvent) key() string { return "telemetry/" + v.Tenant + "/" + v.ID + ".json" }

func (v enterpriseEvent) valid(id string) bool {
	if v.ID != id || uuid.Validate(v.Tenant) != nil || v.Retries < 0 || v.Retries > 10 {
		return false
	}
	if (v.Name != promptRun || v.App != "") && uuid.Validate(v.App) != nil {
		return false
	}
	switch v.Name {
	case suggestionsRun, moderationRun, retrievalRun, toolRun, titleRun:
		return v.Chat != nil && v.Chat.valid(v)
	case promptRun:
		return v.Prompt != nil && v.Prompt.valid()
	case messageRun:
		return uuid.Validate(v.Message) == nil && !v.Stored
	case workflowRun, draftRun:
		return uuid.Validate(v.Execution) == nil && !v.Stored
	case AppCreated, AppUpdated, AppDeleted:
		return true
	case feedbackCreated:
		return uuid.Validate(v.Message) == nil && uuid.Validate(v.Conversation) == nil && uuid.Validate(v.User) == nil &&
			(v.Source == "user" || v.Source == "admin") && (v.Rating == "like" || v.Rating == "dislike")
	}
	return false
}

// Only enqueue after the business transaction has committed. Delivery is
// best effort and errors must never reach the API response or expose content.
func (e *Enterprise) enqueue(ctx context.Context, v enterpriseEvent) {
	v.ID = uuid.NewString()
	if !v.valid(v.ID) {
		return
	}
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	// Discard content before serialization, not just at the collector.
	if !e.cfg.content {
		v.Details = nil
		v.Content = nil
	}
	if e.objects != nil && (v.Content != nil || len(v.Details) > 0) {
		if raw, err := json.Marshal(v); err == nil && len(raw) > 1<<20 && blob.SaveGenerated(work, e.objects, v.key(), raw) == nil {
			v.Content = nil
			v.Details = nil
			v.Stored = true
		}
	}
	if err := e.queue.Enqueue(work, v.ID, v, 24*time.Hour); err != nil {
		e.logger.WarnContext(ctx, "could not queue enterprise telemetry", "case", v.Name)
		if v.Stored {
			e.remove(v)
		}
	}
}

func (e *Enterprise) remove(v enterpriseEvent) {
	if e.objects == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := e.objects.Remove(ctx, v.key()); err != nil {
		e.logger.Warn("could not remove enterprise telemetry payload")
	}
}

func (e *Enterprise) record(ctx context.Context, v enterpriseEvent) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")
	attrs := map[string]any{"dify.event.name": v.Name, "dify.event.signal": "metric_only", "dify.tenant_id": v.Tenant, "dify.app_id": v.App, "dify.event.id": v.ID}
	labels := []attribute.KeyValue{attribute.String("tenant_id", v.Tenant), attribute.String("app_id", v.App)}
	log := e.logger.With("tenant_id", v.Tenant)
	switch v.Name {
	case AppCreated:
		attrs["dify.app.created_at"] = now
		attrs["dify.app.mode"] = v.Mode
		labels = append(labels, attribute.String("mode", v.Mode))
	case AppUpdated:
		attrs["dify.app.updated_at"] = now
	case AppDeleted:
		attrs["dify.app.deleted_at"] = now
	case feedbackCreated:
		if v.Stored && e.cfg.content {
			if !e.restore(ctx, &v) {
				log.InfoContext(ctx, "telemetry.metric_only", "attributes", map[string]any{
					"dify.event.name": "dify.telemetry.rehydration_failed", "dify.event.signal": "metric_only",
					"dify.telemetry.correlation_id": v.ID, "dify.telemetry.payload_type": "feedback_created", "tenant_id": v.Tenant,
					"dify.telemetry.error": "Payload rehydration failed for event_id=" + v.ID,
				})
				return
			}
		}
		log = log.With("user_id", v.User)
		attrs["dify.message.id"] = v.Message
		attrs["dify.conversation.id"] = v.Conversation
		attrs["gen_ai.user.id"] = v.User
		attrs["dify.feedback.rating"] = v.Rating
		attrs["dify.feedback.from_source"] = v.Source
		attrs["dify.feedback.created_at"] = now
		if e.cfg.content && v.Content != nil {
			attrs["dify.feedback.content"] = *v.Content
		}
		labels = append(labels, attribute.String("rating", v.Rating))
	}
	log.InfoContext(ctx, "telemetry.metric_only", "attributes", attrs)
	name := v.Name + ".total"
	if v.Name == feedbackCreated {
		name = "dify.feedback.total"
	}
	e.counters[name].Add(ctx, 1, metric.WithAttributes(labels...))
}

func (e *Enterprise) restore(ctx context.Context, v *enterpriseEvent) bool {
	if e.objects == nil {
		return false
	}
	data, err := e.objects.Read(ctx, v.key(), 32<<20)
	var stored enterpriseEvent
	if err != nil || json.Unmarshal(data, &stored) != nil || stored.ID != v.ID || stored.Tenant != v.Tenant || stored.App != v.App || stored.Name != v.Name || stored.User != v.User || stored.Conversation != v.Conversation || stored.Message != v.Message {
		return false
	}
	v.Content = stored.Content
	v.Details = stored.Details
	return true
}

// Resolve the committed source before taking the deduplication key. Only a
// successfully assembled record consumes the event ID.
func (e *Enterprise) prepare(ctx context.Context, v enterpriseEvent) (func(context.Context), error) {
	scope := Scope{Tenant: v.Tenant, App: v.App}
	switch v.Name {
	case suggestionsRun, moderationRun, retrievalRun, toolRun, titleRun:
		return e.prepareActivity(ctx, scope, v)
	case promptRun:
		if e.ReadNames == nil {
			return nil, db.ErrDelivery
		}
		app, workspace, err := e.ReadNames(ctx, scope)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) { e.prompt(ctx, v, app, workspace) }, nil
	case workflowRun, draftRun:
		if e.ReadWorkflow == nil {
			return nil, db.ErrDelivery
		}
		w, err := e.ReadWorkflow(ctx, scope, v.Execution, v.Name == draftRun)
		if err != nil {
			return nil, err
		}
		if w.Scope != scope || w.Run != v.Execution {
			return nil, ErrSourceMissing
		}
		w.Trace = v.Trace
		return func(ctx context.Context) { e.workflow(ctx, w, v.Name == draftRun) }, nil
	case messageRun:
		if e.ReadMessage == nil {
			return nil, db.ErrDelivery
		}
		m, err := e.ReadMessage(ctx, scope, v.Message)
		if err != nil {
			return nil, err
		}
		if m.Scope != scope || m.ID != v.Message {
			return nil, ErrSourceMissing
		}
		return func(ctx context.Context) { e.message(ctx, m, v.Trace) }, nil
	default:
		return func(ctx context.Context) { e.record(ctx, v) }, nil
	}
}

func (e *Enterprise) deliver(ctx context.Context) (bool, error) {
	var v enterpriseEvent
	lease, err := e.queue.Claim(ctx, &v, func(id string) bool { return v.valid(id) })
	if err != nil || lease == "" {
		return false, err
	}
	read, cancel := context.WithTimeout(ctx, db.DeliveryLease/2)
	emit, err := e.prepare(read, v)
	cancel()
	if err != nil {
		if !errors.Is(err, ErrSourceMissing) && v.Retries < 10 {
			delay := min(60, 5<<v.Retries)
			v.Retries++
			return true, e.queue.Settle(ctx, v.ID, lease, v, time.Duration(delay)*time.Second)
		}
		e.logger.WarnContext(ctx, "enterprise trace source unavailable", "case", v.Name)
		err = e.queue.Settle(ctx, v.ID, lease, nil, 0)
		if err == nil && v.Stored {
			e.remove(v)
		}
		return true, err
	}
	// Preserve the release's namespace and fail-open deduplication policy.
	key := e.prefix + "telemetry:dedup:" + v.Tenant + ":" + v.ID
	fresh, cacheErr := e.queue.Cache.SetNX(ctx, key, "1", time.Hour).Result()
	if fresh || cacheErr != nil {
		emit(ctx)
	}
	if err = e.queue.Settle(ctx, v.ID, lease, nil, 0); err == nil && v.Stored {
		e.remove(v)
	}
	return true, err
}

func (e *Enterprise) Run(ctx context.Context) error {
	if e == nil || e.meter == nil {
		return nil
	}
	for ctx.Err() == nil {
		worked, err := e.deliver(ctx)
		if worked && err == nil {
			continue
		}
		delay := 250 * time.Millisecond
		if err != nil && ctx.Err() == nil {
			e.logger.WarnContext(ctx, "enterprise telemetry queue unavailable")
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return ctx.Err()
}
