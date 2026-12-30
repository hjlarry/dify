package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Preserve the three rolling 1.21.1 counters across old and new replicas.
var countEmailIP = redis.NewScript(`
if redis.call('GET',KEYS[3]) then return 1 end
local n=tonumber(redis.call("GET",KEYS[1]) or 0)
if n>tonumber(ARGV[1]) then
 if not redis.call("SET",KEYS[2],1,"EX",600,"NX") then redis.call("SETEX",KEYS[3],3600,1) end
 return 1
end
redis.call("SETEX",KEYS[1],60,n+1)
return 0`)

func (s *Sessions) EmailIPLimited(ctx context.Context, ip string, limit int) (bool, error) {
	if s.client == nil || limit <= 0 {
		return false, domain.ErrUnavailable
	}
	key := s.prefix + "email_send_ip_limit_"
	n, err := countEmailIP.Run(ctx, s.client, []string{key + "minute:" + ip, key + "hour:" + ip, key + "freeze:" + ip}, limit).Int()
	return n != 0, err
}

func (s *Sessions) ReserveEmail(ctx context.Context, key, email string, limit int, window time.Duration) (int, error) {
	return s.reserveKey(ctx, key+":"+email, limit, window, uuid.NewString())
}

func (s *Sessions) EmailFailures(ctx context.Context, prefix, email string) (int, error) {
	if s.client == nil {
		return 0, domain.ErrUnavailable
	}
	n, err := s.client.Get(ctx, s.prefix+prefix+":"+email).Int()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return n, err
}

func (s *Sessions) RecordEmailFailure(ctx context.Context, prefix, email string, ttl time.Duration) error {
	key := s.prefix + prefix + ":" + email
	_, err := s.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Incr(ctx, key)
		p.Expire(ctx, key, ttl)
		return nil
	})
	return err
}

func (s *Sessions) tokenIndex(t domain.EmailToken) string {
	subject := t.Subject
	if subject == "" && t.Account != nil {
		subject = *t.Account
	}
	if subject == "" {
		return ""
	}
	return s.prefix + t.Type + ":account:" + subject
}

func (s *Sessions) CreateEmailToken(ctx context.Context, t domain.EmailToken, ttl time.Duration, mail *domain.AccountMail) error {
	if s.client == nil || t.Type == "" || t.Email == "" || uuid.Validate(t.Token) != nil || ttl < time.Millisecond {
		return domain.ErrUnavailable
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	base := s.prefix + t.Type + ":token:"
	index := s.tokenIndex(t)
	watch := []string{index}
	if old := t.Predecessor; old != nil {
		if index == "" || s.tokenIndex(*old) != index || old.Token == "" || old.Snapshot == "" {
			return domain.ErrInvite
		}
		watch = append(watch, base+old.Token)
	}
	stage := func(p redis.Pipeliner) error {
		p.Set(ctx, base+t.Token, data, ttl)
		if index != "" {
			p.Set(ctx, index, t.Token, ttl)
		}
		if mail != nil {
			return s.stageMail(ctx, p, *mail, ttl)
		}
		return nil
	}
	if index == "" {
		_, err = s.client.TxPipelined(ctx, stage)
		return err
	}
	// Replacing a code must also invalidate the previous token. A racing
	// replacement cannot leave two usable codes for one account.
	for attempts := 0; attempts < 4; attempts++ {
		err = s.client.Watch(ctx, func(tx *redis.Tx) error {
			prior, err := tx.Get(ctx, index).Result()
			if err != nil && !errors.Is(err, redis.Nil) {
				return err
			}
			if old := t.Predecessor; old != nil {
				if prior != old.Token {
					return domain.ErrInvite
				}
				raw, err := tx.Get(ctx, base+prior).Result()
				if errors.Is(err, redis.Nil) || err == nil && raw != old.Snapshot {
					return domain.ErrInvite
				}
				if err != nil {
					return err
				}
			}
			_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
				if prior != "" {
					p.Del(ctx, base+prior)
				}
				return stage(p)
			})
			return err
		}, watch...)
		if !errors.Is(err, redis.TxFailedErr) {
			return err
		}
	}
	return domain.ErrUnavailable
}

func (s *Sessions) ReadEmailToken(ctx context.Context, kind, token string) (domain.EmailToken, error) {
	var t domain.EmailToken
	if s.client == nil {
		return t, domain.ErrUnavailable
	}
	if token == "" || len(token) > 255 || strings.Contains(token, ":") {
		return t, domain.ErrInvite
	}
	raw, err := s.client.Get(ctx, s.prefix+kind+":token:"+token).Result()
	if errors.Is(err, redis.Nil) {
		return t, domain.ErrInvite
	}
	if err != nil {
		return t, err
	}
	if json.Unmarshal([]byte(raw), &t) != nil || t.Type != kind || t.Email == "" {
		return domain.EmailToken{}, domain.ErrInvite
	}
	if kind == "email_register" && (t.Code == "" || t.Phase != "" && t.Phase != "register" || t.Account != nil) {
		return domain.EmailToken{}, domain.ErrInvite
	}
	if kind == "change_email" {
		if t.Account == nil || t.OldEmail == "" || t.Phase != "" {
			return domain.EmailToken{}, domain.ErrInvite
		}
		switch t.ChangePhase {
		case "old_email", "old_email_verified":
			if !strings.EqualFold(t.Email, t.OldEmail) {
				return domain.EmailToken{}, domain.ErrInvite
			}
		case "new_email", "new_email_verified":
		default:
			return domain.EmailToken{}, domain.ErrInvite
		}
	}
	if kind == "account_deletion" && (t.Account == nil || t.Phase != "" || t.ChangePhase != "") {
		return domain.EmailToken{}, domain.ErrInvite
	}
	if kind == "reset_password" || kind == "change_email" || kind == "account_deletion" {
		// An account-bound proof must still be the current token.
		if t.Code == "" || t.Subject != "" || t.Workspace != "" || t.Phase != "" && t.Phase != "reset" {
			return domain.EmailToken{}, domain.ErrInvite
		}
		if t.Account != nil {
			if uuid.Validate(*t.Account) != nil {
				return domain.EmailToken{}, domain.ErrInvite
			}
			current, err := s.client.Get(ctx, s.tokenIndex(t)).Result()
			if errors.Is(err, redis.Nil) || err == nil && current != token {
				return domain.EmailToken{}, domain.ErrInvite
			}
			if err != nil {
				return domain.EmailToken{}, err
			}
		}
	}
	t.Snapshot, t.Token = raw, token
	return t, nil
}

// Consume only the exact record checked by the caller. Rotation, failure
// counter reset and invalidation are a single Redis operation.
var exchangeEmailToken = redis.NewScript(`
if redis.call("GET",KEYS[1])~=ARGV[1] then return 0 end
if KEYS[6] and redis.call("EXISTS",KEYS[6])==1 then return 0 end
 if KEYS[2]~="" then
 local current=redis.call("GET",KEYS[2])
 if (current or ARGV[6]=='reset_password' or ARGV[6]=='change_email') and current~=ARGV[2] then return 0 end
 redis.call("DEL",KEYS[2])
end
redis.call("DEL",KEYS[1])
if KEYS[3]~="" then
 redis.call("PSETEX",KEYS[3],ARGV[5],ARGV[4])
 if KEYS[4]~="" then redis.call("PSETEX",KEYS[4],ARGV[5],ARGV[3]) end
end
if KEYS[5]~="" then redis.call("DEL",KEYS[5]) end
return 1`)

func (s *Sessions) ExchangeEmailToken(ctx context.Context, old domain.EmailToken, next *domain.EmailToken, ttl time.Duration, reset string) error {
	if old.Snapshot == "" || old.Token == "" {
		return domain.ErrInvite
	}
	keys := []string{s.prefix + old.Type + ":token:" + old.Token, s.tokenIndex(old), "", "", ""}
	var token string
	var data []byte
	if next != nil {
		if ttl < time.Millisecond || uuid.Validate(next.Token) != nil || next.Token == old.Token {
			return domain.ErrUnavailable
		}
		payload, err := json.Marshal(next)
		if err != nil {
			return err
		}
		data, token = payload, next.Token
		keys[2], keys[3] = s.prefix+next.Type+":token:"+token, s.tokenIndex(*next)
	}
	if reset != "" {
		email := old.Email
		if old.Type == "reset_password" || old.Type == "email_register" || old.Type == "change_email" {
			email = strings.ToLower(email)
		}
		keys[4] = s.prefix + reset + ":" + email
	}
	if old.Type == "email_register" {
		keys = append(keys, keys[0]+":registration_claim")
	}
	n, err := exchangeEmailToken.Run(ctx, s.client, keys, old.Snapshot, old.Token, token, data, ttl.Milliseconds(), old.Type).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrInvite
	}
	return nil
}

// Match the legacy registration_claim key. Registration spans Redis and
// PostgreSQL, so a pre-commit rejection must not burn the verified proof.
var registrationClaim = redis.NewScript(`
local value=redis.call('GET',KEYS[1])
local current=redis.call('GET',KEYS[2])
if ARGV[3]=='claim' then
 local ttl=redis.call('PTTL',KEYS[1])
 if ttl<=0 or value~=ARGV[1] or (current and current~=ARGV[2]) then return 0 end
 redis.call('PSETEX',KEYS[2],ttl,ARGV[2])
 return 1
end
if current~=ARGV[2] then return 0 end
if ARGV[3]=='consume' and value==ARGV[1] then redis.call('DEL',KEYS[1]) end
redis.call('DEL',KEYS[2])
return 1`)

func (s *Sessions) registerTransition(ctx context.Context, t domain.EmailToken, id, op string) error {
	if t.Type != "email_register" || t.Phase != "register" || t.Snapshot == "" || t.Token == "" || id == "" {
		return domain.ErrInvite
	}
	key := s.prefix + "email_register:token:" + t.Token
	ok, err := registrationClaim.Run(ctx, s.client, []string{key, key + ":registration_claim"}, t.Snapshot, id, op).Int()
	if err != nil {
		return err
	}
	if ok != 1 {
		return domain.ErrInvite
	}
	return nil
}

func (s *Sessions) ClaimRegistration(ctx context.Context, t domain.EmailToken) (string, error) {
	id := uuid.NewString()
	if err := s.registerTransition(ctx, t, id, "claim"); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Sessions) SettleRegistration(ctx context.Context, t domain.EmailToken, id string, consume bool) error {
	op := "release"
	if consume {
		op = "consume"
	}
	return s.registerTransition(ctx, t, id, op)
}
