package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SharedSite(ctx context.Context, app identity.WebApp) (domain.Site, error) {
	return s.site(ctx, app, false)
}

func (s *Store) SiteByApp(ctx context.Context, tenant, app string) (domain.Site, error) {
	return s.site(ctx, identity.WebApp{Tenant: tenant, App: app}, true)
}

func (s *Store) site(ctx context.Context, app identity.WebApp, link bool) (domain.Site, error) {
	var out domain.Site
	q := sqlc.New(s.Pool)
	r, err := q.SharedSite(ctx, sqlc.SharedSiteParams{FormLink: link, Tenant: app.Tenant, App: app.App, Code: app.Code, Site: app.Site, ModelConfig: app.ModelConfig})
	if err != nil {
		return out, missing(err, identity.ErrWebMissing)
	}
	out.Enabled, out.Plan, out.Mode = r.EnableSite, r.Plan, r.Mode
	if err = json.Unmarshal(r.Settings, &out.Settings); err != nil {
		return out, err
	}
	if r.CustomConfig != "" {
		if err = json.Unmarshal([]byte(r.CustomConfig), &out.Custom); err != nil {
			return out, err
		}
	}
	// 1.21.1 upgrades old chat rows on the first site read. A concurrent
	// publication must not inherit the mode of the previous model config.
	if !link && r.Mode == "chat" && r.AgentMode != "" {
		var agent struct {
			Enabled  bool
			Strategy string
		}
		if err = json.Unmarshal([]byte(r.AgentMode), &agent); err != nil {
			return out, err
		}
		if agent.Enabled && (agent.Strategy == "react" || agent.Strategy == "function_call") {
			if _, err = q.UpgradeLegacyAgentMode(ctx, sqlc.UpgradeLegacyAgentModeParams{Tenant: app.Tenant, App: app.App, ModelConfig: app.ModelConfig}); err != nil {
				return out, err
			}
			out.Mode = "agent-chat"
		}
	}
	return out, nil
}

// Share the sliding-window keys with the 1.21.1 API during a rollout. The
// check and reservation are atomic across replicas and concurrent links.
var takeWebRequest = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',tonumber(ARGV[1])-tonumber(ARGV[2]))
if redis.call('ZCARD',KEYS[1]) >= tonumber(ARGV[3]) then return 0 end
redis.call('ZADD',KEYS[1],ARGV[1],ARGV[4])
redis.call('EXPIRE',KEYS[1],tonumber(ARGV[2])*2)
return 1`)

func (s *Store) TakeWebRequest(ctx context.Context, key string, limit, window int) (bool, error) {
	if s.Cache == nil {
		return false, identity.ErrUnavailable
	}
	n, err := takeWebRequest.Run(ctx, s.Cache, []string{s.cacheKey(key)}, time.Now().Unix(), window, limit, uuid.NewString()).Int()
	return n == 1, err
}
