package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Sessions) mailIndex() string        { return s.prefix + "go:account_mail:due" }
func (s *Sessions) mailKey(id string) string { return s.prefix + "go:account_mail:body:" + id }

func (s *Sessions) stageMail(ctx context.Context, p redis.Pipeliner, m domain.AccountMail, ttl time.Duration) error {
	if uuid.Validate(m.ID) != nil || m.To == "" || m.Subject == "" || m.HTML == "" || ttl < time.Millisecond {
		return domain.ErrUnavailable
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.Set(ctx, s.mailKey(m.ID), data, ttl)
	p.ZAdd(ctx, s.mailIndex(), redis.Z{Member: m.ID, Score: float64(time.Now().UnixMilli())})
	return nil
}

func (s *Sessions) QueueAccountMail(ctx context.Context, m domain.AccountMail, ttl time.Duration) error {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	_, err := s.client.TxPipelined(ctx, func(p redis.Pipeliner) error { return s.stageMail(ctx, p, m, ttl) })
	return err
}

// The next due time doubles as the lease. A crashed worker leaves the item
// available for redelivery. A stale worker cannot settle a new claim.
var claimAccountMail = redis.NewScript(`
local score=redis.call("ZSCORE",KEYS[1],ARGV[1])
if not score or tonumber(score)>tonumber(ARGV[2]) then return nil end
local body=redis.call("GET",KEYS[2])
if not body then redis.call("ZREM",KEYS[1],ARGV[1]);return nil end
redis.call("ZADD",KEYS[1],ARGV[3],ARGV[1])
return body`)

func (s *Sessions) ClaimAccountMail(ctx context.Context) (domain.AccountMail, bool, error) {
	var m domain.AccountMail
	if s.client == nil {
		return m, false, domain.ErrUnavailable
	}
	for {
		now := time.Now()
		ids, err := s.client.ZRangeWithScores(ctx, s.mailIndex(), 0, 0).Result()
		if err != nil || len(ids) == 0 || ids[0].Score > float64(now.UnixMilli()) {
			return m, false, err
		}
		id := ids[0].Member.(string)
		lease := now.Add(time.Minute).UnixMilli()
		data, err := claimAccountMail.Run(ctx, s.client, []string{s.mailIndex(), s.mailKey(id)}, id, now.UnixMilli(), lease).Text()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return m, false, err
		}
		if json.Unmarshal([]byte(data), &m) != nil || m.ID != id || uuid.Validate(id) != nil || m.To == "" || m.Subject == "" || m.HTML == "" {
			if err := s.SettleAccountMail(ctx, domain.AccountMail{ID: id, Lease: lease}, 0); err != nil {
				return m, false, err
			}
			return domain.AccountMail{}, false, domain.ErrUnavailable
		}
		m.Lease = lease
		return m, true, nil
	}
}

var settleAccountMail = redis.NewScript(`
if tonumber(redis.call("ZSCORE",KEYS[1],ARGV[1]))~=tonumber(ARGV[2]) then return 0 end
if ARGV[3]~="0" and redis.call("SET",KEYS[2],ARGV[4],"XX","KEEPTTL") then
 redis.call("ZADD",KEYS[1],ARGV[3],ARGV[1])
else
 redis.call("ZREM",KEYS[1],ARGV[1])
 redis.call("DEL",KEYS[2])
end
return 1`)

func (s *Sessions) SettleAccountMail(ctx context.Context, m domain.AccountMail, retry time.Duration) error {
	var due int64
	var data []byte
	if retry > 0 {
		m.Attempts++
		due = time.Now().Add(retry).UnixMilli()
		var err error
		data, err = json.Marshal(m)
		if err != nil {
			return err
		}
	}
	n, err := settleAccountMail.Run(ctx, s.client, []string{s.mailIndex(), s.mailKey(m.ID)}, m.ID, m.Lease, due, data).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrUnavailable
	}
	return nil
}
