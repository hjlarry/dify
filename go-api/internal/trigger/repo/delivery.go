package repo

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

type Store struct{ Pool *pgxpool.Pool }

func pending(ctx context.Context, q *sqlc.Queries, d domain.Delivery) (domain.Delivery, error) {
	if d.Log == "" {
		d.Log = uuid.NewString()
	}
	d.Task = uuid.NewString()
	if d.Inputs == nil {
		d.Inputs = map[string]any{}
	}
	inputs, err := json.Marshal(d.Inputs)
	if err != nil {
		return d, err
	}
	meta := "{}"
	if d.Metadata != nil {
		raw, err := json.Marshal(d.Metadata)
		if err != nil {
			return d, err
		}
		meta = string(raw)
	}
	data := map[string]any{"app_id": d.App, "tenant_id": d.Tenant, "workflow_id": d.Workflow, "root_node_id": d.Node, "inputs": d.Inputs, "files": []any{},
		"trigger_type": d.Kind, "trigger_from": strings.TrimPrefix(d.Kind, "trigger-"), "trigger_metadata": d.Metadata}
	if d.Kind == domain.PluginTrigger {
		data["plugin_id"], data["endpoint_id"] = d.Plugin, d.Endpoint
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return d, err
	}
	err = q.AddPendingTrigger(ctx, sqlc.AddPendingTriggerParams{LogID: d.Log, Tenant: d.Tenant, App: d.App, Workflow: d.Workflow, NodeID: d.Node, Metadata: meta,
		Kind: d.Kind, Payload: string(raw), Inputs: string(inputs), Task: d.Task, ActorRole: d.Role, Actor: d.Actor})
	return d, err
}

func (s Store) Record(ctx context.Context, d domain.Delivery) (domain.Delivery, error) {
	return pending(ctx, sqlc.New(s.Pool), d)
}

func (s Store) Reject(ctx context.Context, d domain.Delivery, status, reason string, limitTenant bool) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		updated, err := q.RejectPendingTrigger(ctx, sqlc.RejectPendingTriggerParams{LogID: d.Log, Tenant: d.Tenant, Task: d.Task, Status: status, Failure: reason})
		if err != nil || updated != 1 {
			return err
		}
		if err := refund(ctx, q, d); err != nil {
			return err
		}
		if !limitTenant {
			return nil
		}
		return q.RateLimitAppTriggers(ctx, d.Tenant)
	})
}

// Due advances each plan and records its durable delivery in one short
// transaction. No billing or execution request runs under the plan locks.
func (s Store) Due(ctx context.Context, now time.Time, limit int) ([]domain.Delivery, error) {
	var jobs []domain.Delivery
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		plans, err := q.LockDueWorkflowSchedules(ctx, sqlc.LockDueWorkflowSchedulesParams{Due: pgtype.Timestamp{Time: now.UTC(), Valid: true}, BatchSize: int32(limit)})
		if err != nil {
			return err
		}
		for _, p := range plans {
			next, invalid := domain.Next(p.CronExpression, p.Timezone, now)
			if err = q.AdvanceWorkflowSchedule(ctx, sqlc.AdvanceWorkflowScheduleParams{Tenant: p.Tenant, PlanID: p.ID, NextAt: pgtype.Timestamp{Time: next, Valid: invalid == nil}}); err != nil {
				return err
			}
			job, err := pending(ctx, q, domain.Delivery{Tenant: p.Tenant, App: p.App, Workflow: p.Workflow, Kind: domain.ScheduleTrigger, Node: p.NodeID, Role: "account", Actor: p.Actor})
			if err != nil {
				return err
			}
			if invalid != nil {
				// A malformed pre-upgrade schedule cannot be advanced. Record the
				// failure once and leave it inactive until a corrected publication.
				if _, err = q.RejectPendingTrigger(ctx, sqlc.RejectPendingTriggerParams{LogID: job.Log, Tenant: p.Tenant, Task: job.Task, Status: "failed", Failure: invalid.Error()}); err != nil {
					return err
				}
				continue
			}
			jobs = append(jobs, job)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, nil
}

func (s Store) Interrupted(ctx context.Context, limit int) ([]domain.Delivery, error) {
	rows, err := sqlc.New(s.Pool).RecoverPendingTriggers(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	var jobs []domain.Delivery
	for _, r := range rows {
		d := domain.Delivery{Log: r.LogID, Task: r.Task, Reservation: r.Reservation, Tenant: r.Tenant, App: r.App, Workflow: r.Workflow, Node: r.NodeID, Kind: r.TriggerType, Role: r.CreatedByRole, Actor: r.CreatedBy, Session: r.ActorSession}
		inputs, err := domain.DecodeFields([]byte(r.Inputs))
		if err != nil {
			if err := s.Reject(ctx, d, "failed", "Invalid stored trigger inputs.", false); err != nil {
				return nil, err
			}
			continue
		}
		d.Inputs = inputs
		jobs = append(jobs, d)
	}
	return jobs, nil
}
