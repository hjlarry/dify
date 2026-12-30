package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

// Preserve the 1.21.1 lease and result keys during a rolling cutover. Both
// keys share a Redis Cluster slot. A stale leader cannot publish over a retry.
const joinRefresh = `
local token = redis.call('GET', KEYS[1])
if token then return {0,token} end
redis.call('SET', KEYS[1],ARGV[1],'EX',60)
return {1,ARGV[1]}`

const publishRefresh = `
if redis.call('GET',KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('SET',KEYS[2],ARGV[2],'EX',60)
redis.call('DEL',KEYS[1])
return 1`

type refreshPayload struct {
	Result *connection.RefreshResult `json:"result,omitempty"`
	Error  string                    `json:"error,omitempty"`
}

var refreshErrors = map[string]error{
	"ConnectionCheckUnavailableError":        connection.ErrCheckUnavailable,
	"ConnectionConflictError":                connection.ErrConflict,
	"ConnectionIdentityError":                connection.ErrIdentity,
	"ConnectionNotFoundError":                connection.ErrNotFound,
	"ConnectionConfigurationError":           connection.ErrConfiguration,
	"ConnectionReauthorizationRequiredError": connection.ErrReconnect,
	"ConnectionSecretUnavailableError":       connection.ErrSecret,
}

func refreshErrorName(err error) string {
	for name, target := range refreshErrors {
		if errors.Is(err, target) {
			return name
		}
	}
	return "ConnectionCheckUnavailableError"
}

func readRefresh(payload string, guard connection.Guard) (connection.RefreshResult, error) {
	var zero connection.RefreshResult
	var envelope refreshPayload
	if json.Unmarshal([]byte(payload), &envelope) != nil {
		return zero, connection.ErrCheckUnavailable
	}
	if err, ok := refreshErrors[envelope.Error]; ok {
		return zero, err
	}
	r := envelope.Result
	if envelope.Error != "" || r == nil {
		return zero, connection.ErrCheckUnavailable
	}
	if r.View.ID != guard.ID || r.Revision < guard.Revision {
		return zero, connection.ErrConflict
	}
	switch r.View.State {
	case "connected", "invalid", "reconnect_required":
	default:
		return zero, connection.ErrCheckUnavailable
	}
	switch r.View.Check.Status {
	case "valid", "invalid", "unsupported", "temporarily_unavailable":
	default:
		return zero, connection.ErrCheckUnavailable
	}
	return *r, nil
}

func (s *Store) waitRefresh(ctx context.Context, key, resultKey, token string, guard connection.Guard) (connection.RefreshResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		// Read both keys atomically so a leader finishing during the read cannot
		// look like an expired lease.
		values, err := s.Cache.MGet(ctx, resultKey, key).Result()
		if err != nil || len(values) != 2 {
			break
		}
		if payload, ok := values[0].(string); ok {
			return readRefresh(payload, guard)
		}
		if values[1] != token {
			break
		}
		select {
		case <-ctx.Done():
			return connection.RefreshResult{}, connection.ErrCheckUnavailable
		case <-tick.C:
		}
	}
	return connection.RefreshResult{}, connection.ErrCheckUnavailable
}

func (s *Store) RefreshGuestGrant(ctx context.Context, g connection.Guest, guard connection.Guard, run connection.RefreshOperation) (connection.RefreshResult, error) {
	var zero connection.RefreshResult
	if s.Cache == nil {
		return zero, connection.ErrCheckUnavailable
	}
	key := s.cacheKey(fmt.Sprintf("end_user_connection_refresh:{%s::%s:%s:%d}", g.Tenant, g.User, guard.ID, guard.Revision))
	join, err := s.Cache.Eval(ctx, joinRefresh, []string{key}, strings.ReplaceAll(uuid.NewString(), "-", "")).Slice()
	if err != nil || len(join) != 2 {
		return zero, connection.ErrCheckUnavailable
	}
	token, ok := join[1].(string)
	if !ok || token == "" {
		return zero, connection.ErrCheckUnavailable
	}
	resultKey := key + ":result:" + token
	if join[0] != int64(1) {
		return s.waitRefresh(ctx, key, resultKey, token, guard)
	}
	result, runErr := run(func() error {
		active, err := s.Cache.Get(ctx, key).Result()
		if err != nil || active != token {
			return connection.ErrCheckUnavailable
		}
		return nil
	})
	data := refreshPayload{Result: &result}
	if runErr != nil {
		data = refreshPayload{Error: refreshErrorName(runErr)}
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return zero, connection.ErrCheckUnavailable
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	ok, err = s.Cache.Eval(finish, publishRefresh, []string{key, resultKey}, token, encoded).Bool()
	if err != nil || !ok {
		return zero, connection.ErrCheckUnavailable
	}
	return result, runErr
}
