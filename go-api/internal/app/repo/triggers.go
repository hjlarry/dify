package repo

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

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
			rand.Read(secret[:])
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
