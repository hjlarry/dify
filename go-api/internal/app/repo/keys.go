package repo

import (
	"context"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Keys(ctx context.Context, scope domain.Scope) ([]domain.Key, error) {
	keys := []domain.Key{}
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if err := lockKeyOwner(ctx, q, scope, app); err != nil {
			return err
		}
		items, err := q.ListAppKeys(ctx, sqlc.ListAppKeysParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		for _, it := range items {
			k := domain.Key{ID: it.ID, Type: it.Type, Token: it.Token, Datasets: []string{}, Spaces: []string{}, Created: it.CreatedAt.Time.Unix()}
			if it.LastUsedAt.Valid {
				v := it.LastUsedAt.Time.Unix()
				k.LastUsed = &v
			}
			keys = append(keys, k)
		}
		return nil
	})
	return keys, err
}

func (s *Store) CreateKey(ctx context.Context, scope domain.Scope) (domain.Key, error) {
	return s.createKey(ctx, scope, false)
}

// The read and optional insert share the application row lock with regular
// key creation. Never hand an existing API token to the migration command.
func (s *Store) EnsureMigrationKey(ctx context.Context, scope domain.Scope) (bool, error) {
	key, err := s.createKey(ctx, scope, true)
	return err == nil && key.ID != "", err
}

func (s *Store) createKey(ctx context.Context, scope domain.Scope, reuse bool) (domain.Key, error) {
	var key domain.Key
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if err := lockKeyOwner(ctx, q, scope, app); err != nil {
			return err
		}
		if app.Mode == "agent" {
			state, err := readSettings(ctx, q, scope, app.Mode)
			if err != nil {
				return err
			}
			if !state.Ready {
				return domain.ErrAgentNotPublished
			}
		}
		keys, err := q.ListAppKeys(ctx, sqlc.ListAppKeysParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		if reuse && len(keys) > 0 {
			return nil
		}
		if len(keys) >= 10 {
			return domain.ErrMaxKeys
		}
		token, err := code(24)
		if err != nil {
			return err
		}
		it, err := q.CreateAppKey(ctx, sqlc.CreateAppKeyParams{Tenant: scope.Tenant, App: scope.App, Token: "app-" + token})
		if err != nil {
			return err
		}
		key = domain.Key{ID: it.ID, Type: it.Type, Token: it.Token, Datasets: []string{}, Spaces: []string{}, Created: it.CreatedAt.Time.Unix()}
		return nil
	})
	return key, err
}

func (s *Store) DeleteKey(ctx context.Context, scope domain.Scope, id string) error {
	var token string
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if err := lockKeyOwner(ctx, q, scope, app); err != nil {
			return err
		}
		var err error
		token, err = q.DeleteAppKey(ctx, sqlc.DeleteAppKeyParams{Tenant: scope.Tenant, App: scope.App, KeyID: id})
		return missing(err, domain.ErrKeyMissing)
	})
	if err != nil || s.Cache == nil {
		return err
	}
	// Go authorizes from live rows. Evict the previous service's cache
	// only after commit, including when the HTTP caller has disconnected.
	flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	key := "api_token:app:" + token
	pipe := s.Cache.Pipeline()
	pipe.Del(flush, s.cacheKey(key))
	pipe.SRem(flush, s.cacheKey("tenant_tokens:"+scope.Tenant), key)
	if _, err := pipe.Exec(flush); err != nil {
		slog.WarnContext(ctx, "could not clear legacy app key cache after revocation", "app_id", scope.App, "key_id", id)
	}
	return nil
}

func lockKeyOwner(ctx context.Context, q *sqlc.Queries, sc domain.Scope, app sqlc.LockAppRow) error {
	if app.Status != "normal" || sc.Agent != "" && app.Mode != "agent" {
		return domain.ErrMissing
	}
	if app.Mode == "agent" {
		return lockBoundAgent(ctx, q, sc, sc.Agent)
	}
	return nil
}

func (s *Store) AgentApplication(ctx context.Context, tenant, agent string) (string, error) {
	app, err := sqlc.New(s.Pool).RosterAgentApplication(ctx, sqlc.RosterAgentApplicationParams{Tenant: tenant, Agent: agent})
	return app, missing(err, domain.ErrMissing)
}
