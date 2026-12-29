package repo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type DebugEvents struct {
	Redis  *redis.Client
	Prefix string
}

func (s DebugEvents) key(k string) string {
	if s.Prefix == "" {
		return k
	}
	return s.Prefix + ":" + k
}

// Preserve the tenant hash tag, address and five-minute lifetime used by
// RedisTriggerDebugRepository. Each poll either consumes or registers.
var selectEvent = redis.NewScript(`
local event=redis.call('GET',KEYS[1])
if event then redis.call('DEL',KEYS[1]); return event end
redis.call('SADD',KEYS[2],ARGV[1])
redis.call('EXPIRE',KEYS[2],300)
return false`)
var notifyEvent = redis.NewScript(`
local waiting=redis.call('SMEMBERS',KEYS[1])
if #waiting>0 then
    redis.call('DEL',KEYS[1])
    for i=1,#waiting do redis.call('SET',ARGV[1]..waiting[i],ARGV[2],'EX',300) end
end
return #waiting`)

func webhookKey(tenant, app, node string) string {
	return "webhook_trigger_debug_waiting_pool:{" + tenant + "}:" + app + ":" + node
}

func (s DebugEvents) NotifyWebhook(ctx context.Context, r domain.WebhookRoute, data domain.Fields) (int, error) {
	return s.notify(ctx, r.Tenant, webhookKey(r.Tenant, r.App, r.Node), data)
}

func (s DebugEvents) notify(ctx context.Context, tenant, pool string, data domain.Fields) (int, error) {
	if s.Redis == nil {
		return 0, nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	return notifyEvent.Run(ctx, s.Redis, []string{s.key(pool)}, s.key("trigger_debug_inbox:{"+tenant+"}:"), raw).Int()
}

func (s DebugEvents) PollWebhook(ctx context.Context, p run.Principal, node string) (domain.Fields, error) {
	event, err := s.poll(ctx, p, node, webhookKey(p.Tenant, p.App, node))
	if err != nil || event == nil {
		return nil, err
	}
	payload, _ := event["payload"].(domain.Fields)
	if event["node_id"] != node || payload == nil {
		return nil, nil
	}
	if inputs, ok := payload["inputs"].(domain.Fields); ok {
		return inputs, nil
	}
	data, _ := payload["webhook_data"].(domain.Fields)
	if data == nil {
		return nil, nil
	}
	return domain.WebhookInputs(data), nil
}

func (s DebugEvents) poll(ctx context.Context, p run.Principal, node, pool string) (domain.Fields, error) {
	if s.Redis == nil {
		return nil, domain.ErrUnavailable
	}
	address := fmt.Sprintf("%x", sha256.Sum256([]byte(p.User+"|"+p.App+"|"+node)))
	keys := []string{s.key("trigger_debug_inbox:{" + p.Tenant + "}:" + address), s.key(pool)}
	raw, err := selectEvent.Run(ctx, s.Redis, keys, address).Text()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return domain.DecodeFields([]byte(raw))
}

// Only one simultaneous observer consumes a due schedule preview.
var consumeTick = redis.NewScript(`
if redis.call('GET',KEYS[1])==ARGV[1] then return redis.call('DEL',KEYS[1]) end
return 0`)

func (s DebugEvents) PollSchedule(ctx context.Context, p run.Principal, node string, plan domain.Schedule, now time.Time) (bool, error) {
	if s.Redis == nil {
		return false, domain.ErrUnavailable
	}
	key := fmt.Sprintf("schedule_debug_runtime:%s:%s:%s:%s:%x", p.Tenant, p.User, p.App, node, sha256.Sum256([]byte(plan.Expression)))
	stored := s.key(key)
	raw, err := s.Redis.GetEx(ctx, stored, 300*time.Second).Bytes()
	if errors.Is(err, redis.Nil) {
		next, err := domain.Next(plan.Expression, plan.Zone, now)
		if err != nil {
			return false, err
		}
		raw, err = json.Marshal(domain.Fields{"cache_key": key, "timezone": plan.Zone, "cron_expression": plan.Expression, "next_run_at": next.UTC().Format("2006-01-02T15:04:05")})
		if err != nil {
			return false, err
		}
		return false, s.Redis.SetNX(ctx, stored, raw, 300*time.Second).Err()
	}
	if err != nil {
		return false, err
	}
	var runtime struct {
		Next string `json:"next_run_at"`
	}
	if err := json.Unmarshal(raw, &runtime); err != nil {
		return false, err
	}
	at, err := time.Parse("2006-01-02T15:04:05", runtime.Next)
	if err != nil || at.After(now) {
		return false, err
	}
	n, err := consumeTick.Run(ctx, s.Redis, []string{stored}, raw).Int()
	return n == 1, err
}

func pluginKey(tenant, provider, subscription, event string) string {
	return "plugin_trigger_debug_waiting_pool:{" + tenant + "}:" + provider + ":" + subscription + ":" + event
}

func (s DebugEvents) NotifyPlugin(ctx context.Context, c domain.Callback, event string) (int, error) {
	return s.notify(ctx, c.Tenant, pluginKey(c.Tenant, c.Provider, c.Subscription, event), domain.Fields{
		"request_id": c.ID, "timestamp": time.Now().Unix(), "user_id": c.Session, "name": event, "subscription_id": c.Subscription, "provider_id": c.Provider,
	})
}

func (s DebugEvents) PollPlugin(ctx context.Context, p run.Principal, node, provider, subscription, event string) (string, error) {
	v, err := s.poll(ctx, p, node, pluginKey(p.Tenant, provider, subscription, event))
	if err != nil || v == nil {
		return "", err
	}
	if v["name"] != event || v["provider_id"] != provider || v["subscription_id"] != subscription {
		return "", nil
	}
	id, _ := v["request_id"].(string)
	return id, nil
}
