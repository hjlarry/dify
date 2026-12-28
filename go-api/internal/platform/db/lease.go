package db

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var renewLease = redis.NewScript(`if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('pexpire',KEYS[1],ARGV[2]) end return 0`)
var unlockLease = redis.NewScript(`if redis.call('get',KEYS[1])==ARGV[1] then return redis.call('del',KEYS[1]) end return 0`)

// Lease cancels Context on renewal failure. Call Renew before committing
// external results and still compare the database snapshot on write.
type Lease struct {
	Context    context.Context
	stop       context.CancelFunc
	done       chan struct{}
	cache      *redis.Client
	key, token string
	ttl        time.Duration
}

// TryLease returns (nil, nil) on contention. This lets waiters check the
// materialized value before contending for the same key again.
func TryLease(ctx context.Context, cache *redis.Client, key string, ttl time.Duration) (*Lease, error) {
	if ttl < time.Millisecond || cache == nil || key == "" {
		return nil, errors.New("invalid Redis lease configuration")
	}
	token := uuid.NewString()
	locked, err := cache.SetNX(ctx, key, token, ttl).Result()
	if err != nil || !locked {
		return nil, err
	}
	lease, stop := context.WithCancel(ctx)
	l := &Lease{Context: lease, stop: stop, done: make(chan struct{}), cache: cache, key: key, token: token, ttl: ttl}
	go func() {
		defer close(l.done)
		ticker := time.NewTicker(ttl / 3)
		defer ticker.Stop()
		for {
			select {
			case <-lease.Done():
				return
			case <-ticker.C:
				if !l.Renew() {
					return
				}
			}
		}
	}()
	return l, nil
}

func (l *Lease) Renew() bool {
	v, err := renewLease.Run(l.Context, l.cache, []string{l.key}, l.token, l.ttl.Milliseconds()).Int64()
	if err != nil || v != 1 {
		l.stop()
		return false
	}
	return true
}
func (l *Lease) Release() {
	l.stop()
	<-l.done
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.Context), 2*time.Second)
	defer cancel()
	unlockLease.Run(ctx, l.cache, []string{l.key}, l.token)
}
