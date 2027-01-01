package repo

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

const preferenceTTL = 10 * time.Minute

type EngineStore struct {
	db     *pgxpool.Pool
	cache  *redis.Client
	prefix string
	local  *lru.Cache
	owners *lru.Cache
}

type cachedEngine struct {
	choice, revision string
	until            time.Time
}

func NewEngineStore(db *pgxpool.Pool, cache *redis.Client, prefix string) *EngineStore {
	if prefix != "" {
		prefix += ":"
	}
	local, _ := lru.New(4096)
	owners, _ := lru.New(8192)
	return &EngineStore{db: db, cache: cache, prefix: prefix + "engine_route:", local: local, owners: owners}
}

func (s *EngineStore) PendingApprovals(ctx context.Context, tenant string) (int64, error) {
	return sqlc.New(s.db).PendingWorkflowApprovals(ctx, tenant)
}

func (s *EngineStore) Rules(ctx context.Context, tenant string) (domain.EngineRules, error) {
	var rules domain.EngineRules
	key := s.prefix + "tenant:" + tenant
	// The emergency switch and rollout are live even on a local hit. An
	// opaque revision invalidates all replicas on a write or Redis reset.
	keys := []string{s.prefix + "kill_switch", s.prefix + "rollout_percent", s.prefix + "revision"}
	entry, _ := s.local.Get(tenant)
	cached, _ := entry.(cachedEngine)
	warm := time.Now().Before(cached.until)
	if !warm {
		keys = append(keys, key)
	}
	values, err := s.cache.MGet(ctx, keys...).Result()
	if err != nil {
		return rules, err
	}
	rules.ForceClassic = values[0] == domain.ClassicEngine
	if raw, ok := values[1].(string); ok {
		rules.Rollout, _ = strconv.Atoi(raw)
	}
	revision, _ := values[2].(string)
	if warm && revision != "" && cached.revision == revision {
		rules.Preference = cached.choice
		return rules, nil
	}
	if revision == "" {
		// Do not cache a result across the creation of a new revision.
		if err := s.cache.SetNX(ctx, keys[2], uuid.NewString(), 0).Err(); err != nil {
			return rules, err
		}
	}
	var raw string
	if warm {
		raw, err = s.cache.Get(ctx, key).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return rules, err
		}
	} else {
		raw, _ = values[3].(string)
	}
	if raw == domain.GoEngine || raw == domain.ClassicEngine {
		rules.Preference = raw
	} else {
		choice, err := sqlc.New(s.db).WorkspaceEngine(ctx, tenant)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return rules, err
		}
		rules.Preference = choice
		if raw == "" && choice != "" {
			// Never replace a concurrent writer's choice.
			if err := s.cache.SetNX(ctx, key, choice, preferenceTTL).Err(); err != nil {
				return rules, err
			}
		}
	}
	if revision != "" && (raw == "" || raw == rules.Preference) {
		s.local.Add(tenant, cachedEngine{choice: rules.Preference, revision: revision, until: time.Now().Add(5 * time.Second)})
	}
	return rules, nil
}

// A previous writer must not overwrite a more recent choice after commit.
var publishEngine = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("SET", KEYS[1], ARGV[2], "EX", ARGV[3])
end
return 0`)

func (s *EngineStore) Choose(ctx context.Context, actor domain.ConsoleSubject, engine string) error {
	key := s.prefix + "tenant:" + actor.ID
	marker := uuid.NewString()
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		changed, err := sqlc.New(tx).SetWorkspaceEngine(ctx, sqlc.SetWorkspaceEngineParams{
			Account: actor.AccountID, Tenant: actor.ID, Engine: engine,
		})
		if err != nil {
			return err
		}
		if changed != 1 {
			return domain.ErrEngineManager
		}
		// While the row is locked, invalidate any cached value. Readers see
		// only committed data even if the writer exits before publication.
		_, err = s.cache.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, key, marker, 30*time.Second)
			p.Set(ctx, s.prefix+"revision", marker, 0)
			return nil
		})
		return err
	})
	if err != nil {
		return err
	}
	s.local.Remove(actor.ID)
	return publishEngine.Run(ctx, s.cache, []string{key}, marker, engine, int(preferenceTTL/time.Second)).Err()
}
