package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func (s Store) Endpoint(ctx context.Context, endpoint string) (domain.Subscription, error) {
	var sub domain.Subscription
	if s.Pool == nil {
		return sub, domain.ErrSubscription
	}
	rows, err := sqlc.New(s.Pool).LookupTriggerEndpoint(ctx, endpoint)
	if err != nil || len(rows) > 1 {
		return sub, domain.ErrSubscription
	}
	if len(rows) == 0 {
		return sub, domain.ErrEndpoint
	}
	r := rows[0]
	params, err := domain.DecodeFields([]byte(r.Parameters))
	if err != nil {
		return sub, domain.ErrSubscription
	}
	sub = domain.Subscription{ID: r.ID, Tenant: r.Tenant, Endpoint: r.EndpointID, Owner: r.Owner, Provider: r.ProviderID, CredentialType: r.CredentialType,
		Credentials: strings.TrimSpace(r.Credentials), Properties: strings.TrimSpace(r.Properties), Parameters: params, Expires: r.ExpiresAt, CredentialExpires: r.CredentialExpiresAt}
	return sub, nil
}

func (s Store) Accept(ctx context.Context, c domain.Callback) error {
	payload, err := json.Marshal(c.Payload)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.AcceptTriggerCallback(ctx, sqlc.AcceptTriggerCallbackParams{Callback: c.ID, Tenant: c.Tenant, Subscription: c.Subscription, Endpoint: c.Endpoint, Provider: c.Provider, Identifier: c.Identifier, ActorSession: c.Session, Raw: c.Raw, Payload: payload})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrEndpoint
		}
		for _, name := range c.Events {
			if _, err = q.EnqueueTriggerEvent(ctx, sqlc.EnqueueTriggerEventParams{Tenant: c.Tenant, Callback: c.ID, Event: name}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s Store) Callback(ctx context.Context, tenant, id string, debug bool) (domain.Callback, error) {
	var c domain.Callback
	r, err := sqlc.New(s.Pool).TriggerCallback(ctx, sqlc.TriggerCallbackParams{Tenant: tenant, Callback: id, Debug: debug})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, domain.ErrUnavailable
	}
	if err != nil {
		return c, err
	}
	payload, err := domain.DecodeFields(r.Payload)
	if err != nil {
		return c, err
	}
	return domain.Callback{ID: id, Tenant: tenant, Subscription: r.Subscription, Provider: r.ProviderID, Endpoint: r.EndpointID, Identifier: r.Identifier, Session: r.SessionID, Raw: r.RequestBytes, Payload: payload}, nil
}

func (s Store) ClaimPlugin(ctx context.Context, seconds int32) (domain.PluginTask, bool, error) {
	lease := uuid.NewString()
	r, err := sqlc.New(s.Pool).ClaimTriggerDelivery(ctx, sqlc.ClaimTriggerDeliveryParams{Lease: lease, Seconds: seconds})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PluginTask{}, false, nil
	}
	if err != nil {
		return domain.PluginTask{}, false, err
	}
	return domain.PluginTask{Delivery: domain.Delivery{Log: r.Delivery, Tenant: r.Tenant, App: r.App, Workflow: r.Workflow, Node: r.NodeID, Kind: domain.PluginTrigger,
		Endpoint: r.EndpointID, Plugin: r.ProviderID, Session: r.SessionID, Role: "end_user", Reservation: r.Reservation},
		Callback: r.Callback, Event: r.EventName, Lease: lease, Interrupted: r.State == "invoking"}, true, nil
}

func (s Store) PluginNode(ctx context.Context, t domain.PluginTask) (json.RawMessage, error) {
	graph, err := sqlc.New(s.Pool).PluginTriggerGraph(ctx, sqlc.PluginTriggerGraphParams{Delivery: t.Log, Lease: t.Lease})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrUnavailable
	}
	if err != nil {
		return nil, err
	}
	return domain.NodeConfig(graph, t.Node, domain.PluginTrigger)
}

func leased(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrInvocationLease
	}
	return nil
}

func (s Store) Invoking(ctx context.Context, t domain.PluginTask, seconds int32) error {
	return leased(sqlc.New(s.Pool).StartTriggerInvocation(ctx, sqlc.StartTriggerInvocationParams{Delivery: t.Log, Lease: t.Lease, Tenant: t.Tenant, Reservation: t.Reservation, Seconds: seconds}))
}

// SavePlugin atomically replaces the invocation lease with the pending
// workflow log. Interrupted admission can recover the stored variables.
func (s Store) SavePlugin(ctx context.Context, t domain.PluginTask) (domain.Delivery, error) {
	var d domain.Delivery
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := leased(q.AdmitTriggerInvocation(ctx, sqlc.AdmitTriggerInvocationParams{Delivery: t.Log, Lease: t.Lease})); err != nil {
			return err
		}
		var err error
		d, err = pending(ctx, q, t.Delivery)
		return err
	})
	return d, err
}

// FinishPlugin discards cancelled events, or records a redacted failure.
func (s Store) FinishPlugin(ctx context.Context, t domain.PluginTask, status, reason string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := leased(q.RemoveTriggerDelivery(ctx, sqlc.RemoveTriggerDeliveryParams{Delivery: t.Log, Lease: t.Lease})); err != nil {
			return err
		}
		if err := refund(ctx, q, t.Delivery); err != nil {
			return err
		}
		if status == "rate_limited" {
			if err := q.RateLimitAppTriggers(ctx, t.Tenant); err != nil {
				return err
			}
		}
		if status == "" || t.Actor == "" {
			return nil
		}
		d, err := pending(ctx, q, t.Delivery)
		if err != nil {
			return err
		}
		if err = leased(q.RejectPendingTrigger(ctx, sqlc.RejectPendingTriggerParams{Tenant: t.Tenant, LogID: t.Log, Task: d.Task, Status: status, Failure: reason})); err != nil {
			return err
		}
		if status != "failed" || t.Metadata == nil && !t.Interrupted {
			return nil
		}
		// A plugin invocation failed before workflow admission. Keep the
		// terminal zero-step run, app log and trigger log in this transaction.
		runID := uuid.NewString()
		n, err := q.FailedPluginExecution(ctx, sqlc.FailedPluginExecutionParams{Delivery: t.Log, Tenant: t.Tenant, App: t.App, RunID: runID, Callback: t.Callback, EventName: t.Event})
		if err != nil || n == 0 {
			return err
		}
		return q.RecordWorkflowAppLog(ctx, sqlc.RecordWorkflowAppLogParams{RunID: runID, Tenant: t.Tenant, App: t.App, Origin: "service-api"})
	})
}

func (s Store) TrimPlugins(ctx context.Context) error {
	q := sqlc.New(s.Pool)
	if err := q.TrimTriggerDeliveries(ctx); err != nil {
		return err
	}
	return q.TrimTriggerCallbacks(ctx)
}

func refund(ctx context.Context, q *sqlc.Queries, d domain.Delivery) error {
	if d.Kind != domain.PluginTrigger || d.Reservation == "" {
		return nil
	}
	return q.PendingTriggerRefund(ctx, sqlc.PendingTriggerRefundParams{Delivery: d.Log, Tenant: d.Tenant, App: d.App, Reservation: d.Reservation})
}

func (s Store) ClaimRefund(ctx context.Context) (domain.Delivery, bool, error) {
	r, err := sqlc.New(s.Pool).ClaimTriggerRefund(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Delivery{}, false, nil
	}
	if err != nil {
		return domain.Delivery{}, false, err
	}
	return domain.Delivery{Log: r.Delivery, Tenant: r.Tenant, App: r.App, Kind: domain.PluginTrigger, Reservation: r.Reservation}, true, nil
}

func (s Store) Refunded(ctx context.Context, d domain.Delivery) error {
	return sqlc.New(s.Pool).SettleTriggerRefund(ctx, sqlc.SettleTriggerRefundParams{Delivery: d.Log, Tenant: d.Tenant, Reservation: d.Reservation})
}
