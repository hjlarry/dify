package repo

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/redis/go-redis/v9"
)

// Go records activity on the request path. The 1.21.1 service instead wrote
// expiring Redis keys, including during a rolling handoff to the Go worker.
func (s *Sessions) FlushTokenUsage(ctx context.Context, db *pgxpool.Pool) error {
	prefix := s.prefix + "api_token_active:"
	match := strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[").Replace(prefix) + "*"
	const limit = 200
	var cursor uint64
	for {
		keys, next, err := s.client.Scan(ctx, cursor, match, limit).Result()
		if err != nil {
			return err
		}
		for len(keys) > 0 {
			n := min(limit, len(keys))
			if err = s.flushUsageBatch(ctx, prefix, keys[:n], sqlc.New(db).FlushTokenUsage); err != nil {
				return err
			}
			keys = keys[n:]
		}
		if next == 0 {
			return nil
		}
		cursor = next
	}
}

// A request arriving between MGET and commit must survive this batch.
var acknowledgeActivity = redis.NewScript(`
for i, key in ipairs(KEYS) do
    if redis.call('GET',key)==ARGV[i] then redis.call('DEL',key) end
end
return 1
`)

func (s *Sessions) flushUsageBatch(ctx context.Context, prefix string, keys []string, store func(context.Context, []byte) error) error {
	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return err
	}
	type activity struct {
		Scope string    `json:"scope"`
		Token string    `json:"token"`
		At    time.Time `json:"used_at"`
	}
	var entries []activity
	var seen []string
	var stamps []any
	for i, key := range keys {
		suffix, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		stamp, ok := values[i].(string)
		if !ok {
			continue
		}
		seen = append(seen, key)
		stamps = append(stamps, stamp)
		scope, token, ok := strings.Cut(suffix, ":")
		if !ok || scope == "None" || token == "" || !utf8.ValidString(suffix) || strings.ContainsRune(suffix, 0) {
			continue
		}
		at, err := time.Parse("2006-01-02T15:04:05", stamp)
		if err != nil {
			at, err = time.Parse(time.RFC3339Nano, stamp)
		}
		if err == nil && at.UTC().Year() > 0 && at.UTC().Year() <= 9999 {
			entries = append(entries, activity{scope, token, at.UTC()})
		}
	}
	if len(entries) > 0 {
		payload, err := json.Marshal(entries)
		if err != nil {
			return err
		}
		if err = store(ctx, payload); err != nil {
			return err
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return acknowledgeActivity.Run(ctx, s.client, seen, stamps...).Err()
}
