package repo

import (
	"context"
	"errors"
	"math"

	"github.com/jackc/pgx/v5"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func (s Store) Webhook(ctx context.Context, id string, debug bool) (domain.WebhookRoute, error) {
	var route domain.WebhookRoute
	if s.Pool == nil {
		return route, domain.ErrUnavailable
	}
	row, err := sqlc.New(s.Pool).ResolveWebhookRoute(ctx, sqlc.ResolveWebhookRouteParams{WebhookID: id, Debug: debug})
	if errors.Is(err, pgx.ErrNoRows) {
		return route, domain.ErrUnavailable
	}
	if err != nil {
		return route, err
	}
	if !debug && row.Status == "rate_limited" {
		return route, domain.ErrRateLimited
	}
	if row.Workflow == "" || !debug && row.Status != "enabled" {
		return route, domain.ErrUnavailable
	}
	data, err := domain.NodeConfig(row.Graph, row.NodeID, domain.WebhookTrigger)
	if err != nil {
		return route, err
	}
	cfg, err := domain.ParseWebhook(data)
	if err != nil {
		return route, err
	}
	return domain.WebhookRoute{ID: id, Tenant: row.Tenant, App: row.App, Node: row.NodeID, Workflow: row.Workflow, Debug: debug, Config: cfg}, nil
}

func (s Store) WebhookFile(ctx context.Context, route domain.WebhookRoute, u knowledge.Upload) error {
	if u.Tenant != route.Tenant || u.Size < 0 || u.Size > math.MaxInt32 {
		return knowledge.ErrFile
	}
	count, err := sqlc.New(s.Pool).InsertWebhookFile(ctx, sqlc.InsertWebhookFileParams{FileID: u.ID, Actor: u.Actor, Tenant: u.Tenant, App: route.App, WebhookID: route.ID, NodeID: route.Node, ObjectKey: u.Key, Name: u.Name, Media: u.Media, Size: int32(u.Size)})
	if err != nil {
		return err
	}
	if count != 1 {
		return knowledge.ErrFile
	}
	return nil
}
