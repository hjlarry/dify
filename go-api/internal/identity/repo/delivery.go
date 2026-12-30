package repo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// A single sorted set holds both queued and claimed jobs. The score is the
// earliest time another worker may take the job. A distinct receipt fences
// stale workers even when a retry is due at the exact previous lease deadline.
type deliveryQueue struct {
	client *redis.Client
	prefix string
}

func (q deliveryQueue) due() string          { return q.prefix + ":due" }
func (q deliveryQueue) key(id string) string { return q.prefix + ":body:" + id }

func (q deliveryQueue) receipt(id string) string { return q.prefix + ":receipt:" + id }
func (q deliveryQueue) keys(id string) []string  { return []string{q.due(), q.key(id), q.receipt(id)} }

func (q deliveryQueue) stage(ctx context.Context, p redis.Pipeliner, id string, body any, ttl time.Duration) error {
	if uuid.Validate(id) != nil || ttl < time.Millisecond {
		return domain.ErrUnavailable
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	p.Del(ctx, q.receipt(id))
	p.Set(ctx, q.key(id), data, ttl)
	p.ZAdd(ctx, q.due(), redis.Z{Member: id, Score: float64(time.Now().UnixMilli())})
	return nil
}

func (q deliveryQueue) enqueue(ctx context.Context, id string, body any, ttl time.Duration) error {
	if q.client == nil {
		return domain.ErrUnavailable
	}
	_, err := q.client.TxPipelined(ctx, func(p redis.Pipeliner) error { return q.stage(ctx, p, id, body, ttl) })
	return err
}

var claimDelivery = redis.NewScript(`
local score=redis.call("ZSCORE",KEYS[1],ARGV[1])
if not score or tonumber(score)>tonumber(ARGV[2]) then return nil end
local body=redis.call("GET",KEYS[2])
if not body then redis.call("ZREM",KEYS[1],ARGV[1]);return nil end
redis.call("ZADD",KEYS[1],ARGV[3],ARGV[1])
redis.call("SET",KEYS[3],ARGV[4],"PX",ARGV[5])
return body`)

func (q deliveryQueue) claim(ctx context.Context, body any, valid func(string) bool) (string, error) {
	if q.client == nil {
		return "", domain.ErrUnavailable
	}
	for {
		now := time.Now()
		ids, err := q.client.ZRangeWithScores(ctx, q.due(), 0, 0).Result()
		if err != nil || len(ids) == 0 || ids[0].Score > float64(now.UnixMilli()) {
			return "", err
		}
		id := ids[0].Member.(string)
		lease := uuid.NewString()
		data, err := claimDelivery.Run(ctx, q.client, q.keys(id), id, now.UnixMilli(), now.Add(time.Minute).UnixMilli(), lease, time.Minute.Milliseconds()).Text()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return "", err
		}
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		if uuid.Validate(id) != nil || dec.Decode(body) != nil || dec.Decode(new(any)) != io.EOF || !valid(id) {
			if err := q.settle(ctx, id, lease, nil, 0); err != nil {
				return "", err
			}
			return "", domain.ErrUnavailable
		}
		return lease, nil
	}
}

var settleDelivery = redis.NewScript(`
if redis.call("GET",KEYS[3])~=ARGV[2] then return 0 end
redis.call("DEL",KEYS[3])
if ARGV[3]~="0" and redis.call("SET",KEYS[2],ARGV[4],"XX","KEEPTTL") then
 redis.call("ZADD",KEYS[1],ARGV[3],ARGV[1])
else
 redis.call("ZREM",KEYS[1],ARGV[1])
 redis.call("DEL",KEYS[2])
end
return 1`)

func (q deliveryQueue) settle(ctx context.Context, id string, lease string, body any, retry time.Duration) error {
	if q.client == nil {
		return domain.ErrUnavailable
	}
	var due int64
	var data []byte
	if retry > 0 {
		due = time.Now().Add(retry).UnixMilli()
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	n, err := settleDelivery.Run(ctx, q.client, q.keys(id), id, lease, due, data).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrUnavailable
	}
	return nil
}
