package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type Sessions struct {
	client *redis.Client
	prefix string
}

func NewSessions(client *redis.Client, prefix string) *Sessions {
	if prefix != "" {
		prefix += ":"
	}
	return &Sessions{client: client, prefix: prefix}
}
func (s *Sessions) refresh(token string) string  { return s.prefix + "refresh_token:" + token }
func (s *Sessions) account(id string) string     { return s.prefix + "account_refresh_token:" + id }
func (s *Sessions) failures(email string) string { return s.prefix + "login_error_rate_limit:" + email }

// Keep the keys readable by the 1.21.1 Account session gateway. Concurrent
// refreshes can both pass account checks but only one may rotate the token.
var issue = redis.NewScript(`
if ARGV[4] == "rotate" then
    if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
    redis.call("DEL", KEYS[1])
end
redis.call("PSETEX", KEYS[2], ARGV[3], ARGV[1])
redis.call("PSETEX", KEYS[3], ARGV[3], ARGV[2])
return 1`)

func (s *Sessions) Save(ctx context.Context, account, previous, token string, ttl time.Duration) error {
	if s.client == nil || ttl.Milliseconds() <= 0 || account == "" || token == "" {
		return domain.ErrUnavailable
	}
	mode := "login"
	if previous != "" {
		mode = "rotate"
	}
	result, err := issue.Run(ctx, s.client, []string{s.refresh(previous), s.refresh(token), s.account(account)}, account, token, ttl.Milliseconds(), mode).Int()
	if err != nil {
		return err
	}
	if result != 1 {
		return domain.ErrRefresh
	}
	return nil
}

func (s *Sessions) ResolveRefresh(ctx context.Context, token string) (string, error) {
	if s.client == nil {
		return "", domain.ErrUnavailable
	}
	id, err := s.client.Get(ctx, s.refresh(token)).Result()
	if errors.Is(err, redis.Nil) {
		return "", domain.ErrRefresh
	}
	return id, err
}

var revoke = redis.NewScript(`
if redis.call("GET",KEYS[1]) == ARGV[1] then redis.call("DEL",KEYS[1]) end
if redis.call("GET",KEYS[2]) == ARGV[2] then redis.call("DEL",KEYS[2]) end
return 1`)

func (s *Sessions) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	id, err := s.ResolveRefresh(ctx, token)
	if errors.Is(err, domain.ErrRefresh) {
		return nil
	}
	if err != nil {
		return err
	}
	return revoke.Run(ctx, s.client, []string{s.refresh(token), s.account(id)}, id, token).Err()
}
func (s *Sessions) Limited(ctx context.Context, email string) (bool, error) {
	if s.client == nil {
		return false, domain.ErrUnavailable
	}
	count, err := s.client.Get(ctx, s.failures(email)).Int()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	return count > 5, err
}
func (s *Sessions) Failure(ctx context.Context, email string, ttl time.Duration) error {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	key := s.failures(email)
	_, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, ttl)
		return nil
	})
	return err
}
func (s *Sessions) Reset(ctx context.Context, email string) error {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	return s.client.Del(ctx, s.failures(email)).Err()
}

// Keep Python's rl:<scope>:<key> sets, Unix-second scores and expiry. Use
// a single transaction so replicas cannot simultaneously take the last slot.
var reserve = redis.NewScript(`
local now, window = tonumber(ARGV[1]), tonumber(ARGV[2])
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now-window)
if redis.call('ZCARD',KEYS[1]) >= tonumber(ARGV[3]) then
    local oldest = redis.call('ZRANGE',KEYS[1],0,0,'WITHSCORES')
    return math.max(1,tonumber(oldest[2])+window-now)
end
redis.call('ZADD',KEYS[1],now,ARGV[4])
redis.call('EXPIRE',KEYS[1],window*2)
return 0
`)

func (s *Sessions) Reserve(ctx context.Context, bucket string, limit int, window time.Duration) (int, error) {
	if limit > 0 && bucket == "" {
		return 0, domain.ErrUnavailable
	}
	return s.reserveKey(ctx, "rl:"+bucket, limit, window, uuid.NewString())
}

func (s *Sessions) reserveKey(ctx context.Context, bucket string, limit int, window time.Duration, member string) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	if s.client == nil {
		return 0, domain.ErrUnavailable
	}
	if window < time.Second || bucket == "" {
		return 0, domain.ErrUnavailable
	}
	return reserve.Run(ctx, s.client, []string{s.prefix + bucket}, time.Now().Unix(), int64(window/time.Second), limit, member).Int()
}

// Only successful downloads consume the four per-minute slots. Reserve
// before contacting billing so concurrent requests cannot overrun the cap.
func (s *Sessions) WithComplianceLimit(ctx context.Context, sc domain.ConsoleSubject, action func() error) error {
	bucket := "compliance_download_rate_limiter:" + sc.AccountID + ":" + sc.ID
	member := uuid.NewString()
	delay, err := s.reserveKey(ctx, bucket, 4, time.Minute, member)
	if err != nil {
		return err
	}
	if delay > 0 {
		return domain.Reject(429, "compliance_rate_limit", "Rate limit exceeded for downloading compliance report.")
	}
	if err = action(); err != nil {
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return errors.Join(err, s.client.ZRem(done, s.prefix+bucket, member).Err())
	}
	return nil
}

const licenseStatusKey = "enterprise:license:status"

// The Enterprise service is authoritative. Redis failures are cache misses.
func (s *Sessions) CachedLicense(ctx context.Context) string {
	return s.client.Get(ctx, s.prefix+licenseStatusKey).Val()
}

func (s *Sessions) CacheLicense(ctx context.Context, status string, ttl time.Duration) {
	s.client.Set(ctx, s.prefix+licenseStatusKey, status, ttl)
}
