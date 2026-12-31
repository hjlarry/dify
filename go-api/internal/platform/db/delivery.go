package db

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var ErrDelivery = errors.New("invalid or unavailable delivery")

// DeliveryQueue uses a single sorted set that holds both queued and claimed jobs. The score is the
// earliest time another worker may take the job. A distinct receipt fences
// stale workers even when a retry is due at the exact previous lease deadline.
type DeliveryQueue struct {
	Cache  *redis.Client
	Prefix string
	// ScheduleTTL limits the life of scheduled payloads. Zero keeps them
	// until settlement, including while a worker is offline.
	ScheduleTTL time.Duration
}

func (q DeliveryQueue) due() string          { return q.Prefix + ":due" }
func (q DeliveryQueue) key(id string) string { return q.Prefix + ":body:" + id }

func (q DeliveryQueue) receipt(id string) string { return q.Prefix + ":receipt:" + id }
func (q DeliveryQueue) keys(id string) []string  { return []string{q.due(), q.key(id), q.receipt(id)} }

func (q DeliveryQueue) Stage(ctx context.Context, p redis.Pipeliner, id string, body any, ttl time.Duration) error {
	if ttl < time.Millisecond || uuid.Validate(id) != nil || q.Prefix == "" {
		return ErrDelivery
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

func (q DeliveryQueue) Enqueue(ctx context.Context, id string, body any, ttl time.Duration) error {
	if q.Cache == nil {
		return ErrDelivery
	}
	_, err := q.Cache.TxPipelined(ctx, func(p redis.Pipeliner) error { return q.Stage(ctx, p, id, body, ttl) })
	return err
}

var scheduleDelivery = redis.NewScript(`
if redis.call("EXISTS",KEYS[2])==1 then return 0 end
if ARGV[4]=="0" then
 redis.call("SET",KEYS[2],ARGV[3])
else
 redis.call("SET",KEYS[2],ARGV[3],"PX",ARGV[4])
end
redis.call("ZADD",KEYS[1],ARGV[2],ARGV[1])
return 1`)

// Schedule persists a delivery until settlement. Repeating a publication ID
// cannot overwrite the active receipt, retry count or earliest delivery time.
func (q DeliveryQueue) Schedule(ctx context.Context, id string, body any, at time.Time) error {
	if q.Cache == nil || q.Prefix == "" || uuid.Validate(id) != nil || at.IsZero() || q.ScheduleTTL < 0 || q.ScheduleTTL > 0 && q.ScheduleTTL < time.Millisecond {
		return ErrDelivery
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return scheduleDelivery.Run(ctx, q.Cache, []string{q.due(), q.key(id)}, id, at.UnixMilli(), data, q.ScheduleTTL.Milliseconds()).Err()
}

const DeliveryLease = time.Minute

var claimDelivery = redis.NewScript(`
local score=redis.call("ZSCORE",KEYS[1],ARGV[1])
if not score or tonumber(score)>tonumber(ARGV[2]) then return nil end
local body=redis.call("GET",KEYS[2])
if not body then redis.call("ZREM",KEYS[1],ARGV[1]);return nil end
redis.call("ZADD",KEYS[1],ARGV[3],ARGV[1])
redis.call("SET",KEYS[3],ARGV[4],"PX",ARGV[5])
return body`)

func (q DeliveryQueue) Claim(ctx context.Context, body any, valid func(string) bool) (string, error) {
	if q.Cache == nil {
		return "", ErrDelivery
	}
	for {
		now := time.Now()
		ids, err := q.Cache.ZRangeWithScores(ctx, q.due(), 0, 0).Result()
		if err != nil || len(ids) == 0 || ids[0].Score > float64(now.UnixMilli()) {
			return "", err
		}
		id := ids[0].Member.(string)
		lease := uuid.NewString()
		data, err := claimDelivery.Run(ctx, q.Cache, q.keys(id), id, now.UnixMilli(), now.Add(DeliveryLease).UnixMilli(), lease, DeliveryLease.Milliseconds()).Text()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return "", err
		}
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		if uuid.Validate(id) != nil || dec.Decode(body) != nil || dec.Decode(new(any)) != io.EOF || !valid(id) {
			if err := q.Settle(ctx, id, lease, nil, 0); err != nil {
				return "", err
			}
			return "", ErrDelivery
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

func (q DeliveryQueue) Settle(ctx context.Context, id string, lease string, body any, retry time.Duration) error {
	if q.Cache == nil {
		return ErrDelivery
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
	n, err := settleDelivery.Run(ctx, q.Cache, q.keys(id), id, lease, due, data).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDelivery
	}
	return nil
}

var extendDelivery = redis.NewScript(`
if redis.call("GET",KEYS[3])~=ARGV[2] or redis.call("EXISTS",KEYS[2])==0 or not redis.call("ZSCORE",KEYS[1],ARGV[1]) then return 0 end
redis.call("PEXPIRE",KEYS[3],ARGV[3])
redis.call("ZADD",KEYS[1],ARGV[4],ARGV[1])
return 1`)

// Renew moves the visibility deadline together with the receipt. It cannot
// reacquire a job after expiry or extend the lifetime of a transient body.
func (q DeliveryQueue) Renew(ctx context.Context, id, receipt string) error {
	if q.Cache == nil || uuid.Validate(id) != nil || receipt == "" {
		return ErrDelivery
	}
	n, err := extendDelivery.Run(ctx, q.Cache, q.keys(id), id, receipt, DeliveryLease.Milliseconds(), time.Now().Add(DeliveryLease).UnixMilli()).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDelivery
	}
	return nil
}
