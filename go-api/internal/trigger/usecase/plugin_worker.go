package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type PluginQueue interface {
	ClaimPlugin(context.Context, int32) (domain.PluginTask, bool, error)
	PluginNode(context.Context, domain.PluginTask) (json.RawMessage, error)
	Invoking(context.Context, domain.PluginTask, int32) error
	SavePlugin(context.Context, domain.PluginTask) (domain.Delivery, error)
	FinishPlugin(context.Context, domain.PluginTask, string, string) error
	ClaimRefund(context.Context) (domain.Delivery, bool, error)
	Refunded(context.Context, domain.Delivery) error
	TrimPlugins(context.Context) error
}

type PluginWorker struct {
	Plugins    Plugins
	Queue      PluginQueue
	Users      identity.AppUsers
	Admission  execution.Admission
	Dispatcher Dispatcher
	Timeout    time.Duration
}

func (w PluginWorker) RunOnce(ctx context.Context) (bool, error) {
	d, ok, err := w.Queue.ClaimRefund(ctx)
	if err != nil {
		return false, err
	}
	if ok {
		if err = w.Admission.RefundPlugin(ctx, d.Tenant, d.App, d.Log, d.Reservation); err != nil {
			return true, err
		}
		return true, w.Queue.Refunded(ctx, d)
	}
	timeout := w.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ttl := int32(min(int64(timeout/time.Second)+60, 1<<31-1))
	task, found, err := w.Queue.ClaimPlugin(ctx, ttl)
	if !found || err != nil {
		return false, err
	}
	return true, w.process(ctx, task, ttl)
}

func (w PluginWorker) process(ctx context.Context, t domain.PluginTask, ttl int32) error {
	finish := func(status, message string, cause error) error {
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(cause, w.Queue.FinishPlugin(settle, t, status, message))
	}
	user, err := w.Users.AppUser(ctx, t.Tenant, t.App, "trigger", t.Session)
	if err != nil {
		if errors.Is(err, identity.ErrAppMissing) {
			return finish("", "", nil)
		}
		return err
	}
	t.Actor, t.Session = user.EndUserID, user.SessionID
	if t.Interrupted {
		return finish("failed", "Plugin invocation interrupted. The result is unknown.", nil)
	}
	raw, err := w.Queue.PluginNode(ctx, t)
	if errors.Is(err, domain.ErrUnavailable) {
		return finish("", "", nil)
	}
	if err != nil {
		return err
	}
	b, err := domain.ParseBinding(raw)
	if err != nil || b.Event != t.Event {
		return finish("failed", "Invalid plugin trigger binding.", domain.ErrEvent)
	}
	c, err := w.Plugins.Store.Callback(ctx, t.Tenant, t.Callback, false)
	if errors.Is(err, domain.ErrUnavailable) {
		return finish("", "", nil)
	}
	if err != nil {
		return err
	}
	rt, err := w.Plugins.event(ctx, c, b)
	if err != nil {
		return finish("failed", "Could not prepare the plugin trigger.", err)
	}
	t.Metadata = rt.metadata(c)
	t.Reservation, err = w.Admission.ReservePlugin(ctx, t.Tenant, t.Log)
	if errors.Is(err, execution.ErrTriggerQuota) {
		return finish("rate_limited", "Quota limit reached.", err)
	}
	if err != nil {
		return err
	}
	// After this transition an ambiguous failure may be refunded but the
	// external call must never be repeated by a recovery worker.
	if err = w.Queue.Invoking(ctx, t, ttl); err != nil {
		return finish("failed", "Could not start plugin trigger.", err)
	}
	t.Inputs, err = w.Plugins.invoke(ctx, rt)
	if err != nil {
		return finish("failed", "Plugin trigger invocation failed.", err)
	}
	if t.Inputs == nil {
		return finish("", "", nil)
	}
	event, err := w.Queue.SavePlugin(ctx, t)
	if err != nil {
		// Commit acknowledgement may have been lost. Only the owning
		// invocation can be failed; an already linked pending log wins.
		return finish("failed", "Could not persist plugin output.", err)
	}
	return w.Dispatcher.Deliver(ctx, event)
}

func (w PluginWorker) Run(ctx context.Context, logger *slog.Logger) error {
	var nextCleanup time.Time
	for ctx.Err() == nil {
		if now := time.Now(); !now.Before(nextCleanup) {
			if err := w.Queue.TrimPlugins(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("trigger callback cleanup failed")
			}
			nextCleanup = now.Add(time.Minute)
		}
		worked, err := w.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Error("plugin trigger delivery failed", "error", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return ctx.Err()
}
