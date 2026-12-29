package repo

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RetrievalRole(ctx context.Context, c domain.Caller) (string, error) {
	if !c.Valid() || uuid.Validate(c.App) != nil || uuid.Validate(c.User) != nil || uuid.Validate(c.Tenant) != nil || s.Pool == nil {
		return "", domain.ErrForbidden
	}
	return retrievalRole(ctx, sqlc.New(s.Pool), c)
}
func retrievalRole(ctx context.Context, q *sqlc.Queries, c domain.Caller) (string, error) {
	app := c.App
	if c.SourceApp != "" {
		if c.Role != "end-user" || uuid.Validate(c.SourceApp) != nil {
			return "", domain.ErrForbidden
		}
		app = c.SourceApp
	}
	role, err := q.RetrievalPrincipal(ctx, sqlc.RetrievalPrincipalParams{Tenant: c.Tenant, App: app, Actor: c.User, ActorRole: c.Role})
	if err != nil {
		return "", missing(err, domain.ErrForbidden)
	}
	if role == "" {
		return "", domain.ErrForbidden
	}
	return role, nil
}

func (s *Store) Available(ctx context.Context, tenant string, ids []string) ([]string, error) {
	rows, err := sqlc.New(s.Pool).AvailableKnowledge(ctx, sqlc.AvailableKnowledgeParams{Tenant: tenant, Datasets: ids})
	if err != nil {
		return nil, err
	}
	available := map[string]bool{}
	for _, id := range rows {
		available[id] = true
	}
	ordered := make([]string, 0, len(rows))
	for _, id := range ids {
		if available[id] {
			ordered = append(ordered, id)
		}
	}
	return ordered, nil
}

// Preserve the legacy Redis window, including requests rejected for excess use.
var recordKnowledgeRequest = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE",KEYS[1],"-inf",tonumber(ARGV[1])-60000)
redis.call("ZADD",KEYS[1],ARGV[1],ARGV[2])
redis.call("PEXPIRE",KEYS[1],120000)
return redis.call("ZCARD",KEYS[1])`)

func (s *Store) KnowledgeRequests(ctx context.Context, tenant string) (int64, error) {
	if s.Cache == nil {
		return 0, domain.ErrRetrieval
	}
	return recordKnowledgeRequest.Run(ctx, s.Cache, []string{s.Prefix + "rate_limit_" + tenant}, time.Now().UnixMilli(), uuid.NewString()).Int64()
}

func (s *Store) RecordRetrieval(ctx context.Context, c domain.Caller, datasets, segments []string, content string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := retrievalRole(ctx, q, c); err != nil {
			return err
		}
		role := c.Role
		if role == "end-user" {
			role = "end_user"
		}
		for _, id := range datasets {
			n, err := q.AddDatasetQuery(ctx, sqlc.AddDatasetQueryParams{Tenant: c.Tenant, Dataset: id, Actor: c.User, Role: role, Source: "app", App: c.App, Content: content})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrMissing
			}
		}
		if len(segments) == 0 {
			return nil
		}
		return q.RecordKnowledgeHits(ctx, sqlc.RecordKnowledgeHitsParams{Tenant: c.Tenant, Datasets: datasets, Segments: segments})
	})
}
