package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

const importTTL = 10 * time.Minute

func (s *Store) importKey(kind, id string) string {
	return s.cacheKey(kind + ":" + id)
}

func (s *Store) cacheKey(key string) string {
	if s.Prefix != "" {
		key = s.Prefix + ":" + key
	}
	return key
}

func (s *Store) Remember(ctx context.Context, id string, p domain.PendingImport) error {
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(p.Files) > 0 {
		sc := domain.Scope{Tenant: p.Tenant, Account: p.Account}
		if err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return s.registerPackageFiles(ctx, sqlc.New(tx), sc, p.Files) }); err != nil {
			return err
		}
	}
	return s.Cache.Set(ctx, s.importKey("app_import_info", id), payload, importTTL).Err()
}

// Only a matching account in the original workspace may consume the entry.
// A failed ownership check must not invalidate another editor's confirmation.
var consume = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("DEL",KEYS[1])
`)

func (s *Store) Take(ctx context.Context, id string, scope domain.Scope) (domain.PendingImport, error) {
	key := s.importKey("app_import_info", id)
	empty := domain.PendingImport{}
	unavailable := domain.Invalid("Import information expired or does not exist")
	raw, err := s.Cache.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return empty, unavailable
	}
	if err != nil {
		return empty, err
	}
	var p domain.PendingImport
	if json.Unmarshal(raw, &p) != nil || p.Account != scope.Account || p.Tenant != scope.Tenant {
		return empty, unavailable
	}
	ok, err := consume.Run(ctx, s.Cache, []string{key}, raw).Int()
	if err != nil {
		return empty, err
	}
	if ok != 1 {
		return empty, unavailable
	}
	return p, nil
}

type cachedDependencies struct {
	App  string           `json:"app_id"`
	List []map[string]any `json:"dependencies"`
}

func (s *Store) SaveDependencies(ctx context.Context, scope domain.Scope, list []map[string]any) error {
	key := s.importKey("app_check_dependencies", scope.App)
	if len(list) == 0 {
		return s.Cache.Del(ctx, key).Err()
	}
	b, err := json.Marshal(cachedDependencies{scope.App, list})
	if err != nil {
		return err
	}
	return s.Cache.Set(ctx, key, b, importTTL).Err()
}

func (s *Store) Dependencies(ctx context.Context, scope domain.Scope) ([]map[string]any, error) {
	raw, err := s.Cache.Get(ctx, s.importKey("app_check_dependencies", scope.App)).Bytes()
	if errors.Is(err, redis.Nil) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var result cachedDependencies
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.App != "" && result.App != scope.App {
		return nil, domain.ErrMissing
	}
	return result.List, nil
}
