package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Sessions) SaveMCPCode(ctx context.Context, code string, payload domain.MCPAuthorizationCode) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, s.mcpCodeKey("code", code), body, time.Minute).Err()
}

func (s *Sessions) mcpCodeKey(kind, code string) string {
	return s.prefix + "authorization_server:" + kind + ":" + domain.OAuthDigest(code)
}

func (s *Sessions) LoadMCPCode(ctx context.Context, code string) (*domain.MCPAuthorizationCode, error) {
	raw, err := s.client.Get(ctx, s.mcpCodeKey("code", code)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var payload domain.MCPAuthorizationCode
	if err = json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

// The release keeps redemption evidence for ten minutes. Reserve and
// remove the one-minute code in one operation before verifying the proof.
var reserveMCPCode = redis.NewScript(`
if redis.call("EXISTS",KEYS[1])==0 then return 0 end
if not redis.call("SET",KEYS[2],ARGV[1],"EX",600,"NX") then return 0 end
redis.call("DEL",KEYS[1])
return 1
`)

func (s *Sessions) ReserveMCPCode(ctx context.Context, code, grant string) (bool, error) {
	n, err := reserveMCPCode.Run(ctx, s.client, []string{s.mcpCodeKey("code", code), s.mcpCodeKey("code_used", code)}, grant).Int()
	return n == 1, err
}

var releaseOwnedKey = redis.NewScript(`
if redis.call("GET",KEYS[1])==ARGV[1] then return redis.call("DEL",KEYS[1]) end
return 0
`)

func (s *Sessions) ReleaseMCPCode(ctx context.Context, code, grant string) error {
	return releaseOwnedKey.Run(ctx, s.client, []string{s.mcpCodeKey("code_used", code)}, grant).Err()
}

var replayMCPCode = redis.NewScript(`
local id=redis.call("GET",KEYS[1])
if not id then return "" end
redis.call("SETEX",KEYS[2],600,"1")
return id
`)

func (s *Sessions) ReplayMCPCode(ctx context.Context, code string) (string, error) {
	return replayMCPCode.Run(ctx, s.client, []string{s.mcpCodeKey("code_used", code), s.mcpCodeKey("code_replayed", code)}).Text()
}

func (s *Sessions) MCPCodeReplayed(ctx context.Context, code string) (bool, error) {
	n, err := s.client.Exists(ctx, s.mcpCodeKey("code_replayed", code)).Result()
	return n != 0, err
}
