package repo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (s *Sessions) challengeKey(email string) string {
	return fmt.Sprintf("%semail_code_login:challenge:{%x}", s.prefix, sha256.Sum256([]byte(email)))
}

func (s *Sessions) CreateLoginChallenge(ctx context.Context, t domain.EmailToken, attempts int, ttl time.Duration, mail *domain.AccountMail) error {
	if s.client == nil || t.Email == "" || uuid.Validate(t.Token) != nil || len(t.Code) != 6 || attempts <= 0 || ttl < time.Second {
		return domain.ErrLoginCodeUnavailable
	}
	email := strings.ToLower(t.Email)
	b, err := json.Marshal(map[string]any{
		"token_type": "email_code_login", "account_id": t.Account, "email": email, "code": t.Code,
		"challenge_version": 2, "state": "active", "token": t.Token, "remaining_attempts": attempts,
	})
	if err != nil {
		return err
	}
	_, err = s.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, s.challengeKey(email), b, ttl)
		if mail != nil {
			return s.stageMail(ctx, p, *mail, ttl)
		}
		return nil
	})
	if err != nil {
		return domain.ErrLoginCodeUnavailable
	}
	return nil
}

// Keep a short-lived terminal record after v2 completion. Its presence
// prevents fallback to any older per-token challenge for this address.
var verifyLoginChallenge = redis.NewScript(`
local raw=redis.call("GET",KEYS[1])
if not raw then return "missing" end
local ok,t=pcall(cjson.decode,raw)
if not ok or type(t)~="table" or t.token_type~="email_code_login" then return "invalid" end
local legacy=ARGV[1]=="legacy"
local remaining=tonumber(t.remaining_attempts)
if legacy then
 if t.challenge_version~=nil or type(t.email)~="string" or type(t.code)~="string" then return "invalid" end
 if string.lower(t.email)~=ARGV[2] then return "mismatch" end
 remaining=remaining or tonumber(ARGV[5])
else
 if tonumber(t.challenge_version)~=2 or t.state~="active" or t.token~=ARGV[3] then return "invalid" end
 if t.email~=ARGV[2] then return "mismatch" end
 if type(t.code)~="string" then return "invalid" end
end
local function finish(state)
 if legacy then
  redis.call("DEL",KEYS[1])
 else
  local marker={token_type=t.token_type,challenge_version=2,state=state,remaining_attempts=0}
  redis.call("SET",KEYS[1],cjson.encode(marker),"KEEPTTL")
 end
 return state
end
if not remaining or remaining<=0 then return finish("exhausted") end
if t.code==ARGV[4] then return finish("consumed") end
if remaining<=1 then return finish("exhausted") end
t.remaining_attempts=remaining-1
redis.call("SET",KEYS[1],cjson.encode(t),"KEEPTTL")
return "incorrect"
`)

func (s *Sessions) VerifyLoginChallenge(ctx context.Context, email, token, code string, attempts int) error {
	if s.client == nil || attempts <= 0 {
		return domain.ErrLoginCodeUnavailable
	}
	email = strings.ToLower(email)
	check := func(kind, key string) (string, error) {
		return verifyLoginChallenge.Run(ctx, s.client, []string{key}, kind, email, token, code, attempts).Text()
	}
	state, err := check("v2", s.challengeKey(email))
	if err == nil && state == "missing" {
		state, err = check("legacy", s.prefix+"email_code_login:token:"+token)
	}
	if err != nil {
		return domain.ErrLoginCodeUnavailable
	}
	switch state {
	case "consumed":
		return nil
	case "mismatch":
		return domain.ErrEmailMismatch
	case "incorrect", "exhausted":
		return domain.ErrEmailCode
	default:
		return domain.ErrEmailToken
	}
}

func (s *Sessions) ActiveLoginChallenge(ctx context.Context, email, token string) (bool, error) {
	raw, err := s.client.Get(ctx, s.challengeKey(strings.ToLower(email))).Bytes()
	if err == redis.Nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var t struct {
		Email, Token, State string
		Version             int    `json:"challenge_version"`
		Type                string `json:"token_type"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return false, nil
	}
	return t.Type == "email_code_login" && t.Version == 2 && t.State == "active" && t.Token == token && strings.EqualFold(t.Email, email), nil
}
