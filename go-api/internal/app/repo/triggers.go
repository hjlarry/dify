package repo

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	trigger "github.com/langgenius/dify/go-api/internal/trigger/domain"
)

// The caller owns both the app lock and the publication transaction.
// No callback can see a new workflow with the old set of trigger bindings.
func syncTriggers(ctx context.Context, q *sqlc.Queries, scope domain.Scope, graph domain.Graph, publish bool) error {
	items, err := graph.TriggerBindings(publish)
	if err != nil {
		return err
	}
	keep := sqlc.PruneAppTriggersParams{Tenant: scope.Tenant, App: scope.App}
	for _, item := range items {
		if item.Kind == "trigger-webhook" {
			var secret [18]byte
			_, _ = rand.Read(secret[:])
			err = q.BindWorkflowWebhook(ctx, sqlc.BindWorkflowWebhookParams{Tenant: scope.Tenant, App: scope.App, Actor: scope.Account, NodeID: item.Node, WebhookID: base64.RawURLEncoding.EncodeToString(secret[:])})
			if err != nil {
				return err
			}
			keep.WebhookNodes = append(keep.WebhookNodes, item.Node)
		}
		if !publish {
			continue
		}
		err = q.PublishAppTrigger(ctx, sqlc.PublishAppTriggerParams{Tenant: scope.Tenant, App: scope.App, NodeID: item.Node, Kind: item.Kind, Title: item.Title, Provider: item.ProviderName})
		if err != nil {
			return err
		}
		keep.ActiveNodes = append(keep.ActiveNodes, item.Node)
		if item.Subscription != "" {
			err = q.BindWorkflowPlugin(ctx, sqlc.BindWorkflowPluginParams{Tenant: scope.Tenant, App: scope.App, NodeID: item.Node, ProviderID: item.Provider, EventName: item.Event, SubscriptionID: item.Subscription})
			if err != nil {
				return err
			}
			keep.PluginNodes = append(keep.PluginNodes, item.Node)
		}
		if plan := item.Schedule; plan != nil {
			next, err := trigger.Next(plan.Expression, plan.Zone, time.Now())
			if err != nil {
				return domain.Invalid(err.Error())
			}
			err = q.BindWorkflowSchedule(ctx, sqlc.BindWorkflowScheduleParams{Tenant: scope.Tenant, App: scope.App, NodeID: item.Node, Expression: plan.Expression, Zone: plan.Zone, NextRun: pgtype.Timestamp{Time: next, Valid: true}})
			if err != nil {
				return err
			}
			keep.ScheduleNode = item.Node
		}
	}
	if !publish {
		return nil
	}
	return q.PruneAppTriggers(ctx, keep)
}

func (s *Store) triggerApp(ctx context.Context, scope domain.Scope) (*sqlc.Queries, error) {
	q := sqlc.New(s.Pool)
	mode, err := q.ConsoleAppMode(ctx, sqlc.ConsoleAppModeParams{Tenant: scope.Tenant, App: scope.App})
	if err != nil {
		return nil, missing(err, domain.ErrConsoleApp)
	}
	if mode != "workflow" {
		return nil, domain.ErrConsoleApp
	}
	return q, nil
}

func consoleTime(t time.Time) string {
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		layout += ".000000"
	}
	return t.Format(layout)
}

func (s *Store) Webhook(ctx context.Context, scope domain.Scope, node string) (domain.WebhookInfo, error) {
	q, err := s.triggerApp(ctx, scope)
	if err != nil {
		return domain.WebhookInfo{}, err
	}
	w, err := q.WorkflowWebhook(ctx, sqlc.WorkflowWebhookParams{Tenant: scope.Tenant, App: scope.App, NodeID: node})
	if err != nil {
		return domain.WebhookInfo{}, missing(err, domain.ErrWebhook)
	}
	return domain.WebhookInfo{ID: w.ID, Node: w.NodeID, Webhook: w.WebhookID, Created: consoleTime(w.CreatedAt.Time)}, nil
}

func info(t sqlc.AppTrigger) domain.TriggerInfo {
	provider := "None"
	if t.ProviderName != nil {
		provider = *t.ProviderName
	}
	return domain.TriggerInfo{ID: t.ID.String(), Kind: t.TriggerType, Title: t.Title, Node: t.NodeID, Provider: provider, Status: t.Status, Created: consoleTime(t.CreatedAt.Time), Updated: consoleTime(t.UpdatedAt.Time)}
}

func (s *Store) Triggers(ctx context.Context, scope domain.Scope) ([]domain.TriggerInfo, error) {
	q, err := s.triggerApp(ctx, scope)
	if err != nil {
		return nil, err
	}
	rows, err := q.AppTriggerList(ctx, sqlc.AppTriggerListParams{Tenant: scope.Tenant, App: scope.App})
	if err != nil {
		return nil, err
	}
	out := make([]domain.TriggerInfo, 0, len(rows))
	for _, t := range rows {
		out = append(out, info(t))
	}
	return out, nil
}

func (s *Store) EnableTrigger(ctx context.Context, scope domain.Scope, id string, enabled bool) (domain.TriggerInfo, error) {
	var out domain.TriggerInfo
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode != "workflow" || app.Status != "normal" {
			return domain.ErrConsoleApp
		}
		if uuid.Validate(id) != nil {
			return domain.ErrTrigger
		}
		row, err := q.EnableAppTrigger(ctx, sqlc.EnableAppTriggerParams{Tenant: scope.Tenant, App: scope.App, TriggerID: id, Enabled: enabled})
		if err != nil {
			return missing(err, domain.ErrTrigger)
		}
		out = info(row)
		return nil
	})
	if err == domain.ErrMissing {
		err = domain.ErrConsoleApp
	}
	return out, err
}
