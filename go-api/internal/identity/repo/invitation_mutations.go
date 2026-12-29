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

var unlockInvitations = redis.NewScript(`
if redis.call("GET",KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("DEL",KEYS[1])`)

// Use the 1.21.1 admission key across replicas and across the cutover.
// Limit the work to less than the lease, including any SQL commit.
func (s *Sessions) WithInvitations(ctx context.Context, tenant string, action func(context.Context) error) (err error) {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	key, token := s.prefix+"workspace_member_invite:"+tenant, uuid.NewString()
	for {
		acquired, e := s.client.SetNX(ctx, key, token, time.Minute).Result()
		if e != nil {
			return e
		}
		if acquired {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	defer func() {
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		n, e := unlockInvitations.Run(done, s.client, []string{key}, token).Int()
		if e != nil {
			err = errors.Join(err, e)
		} else if n != 1 {
			err = errors.Join(err, domain.ErrMembershipChanged)
		}
	}()
	return action(ctx)
}

func (s *Sessions) InvitationsRevoked(ctx context.Context, tenant, member string) (bool, error) {
	v, err := s.client.Get(ctx, s.prefix+"member_invite:subject:"+tenant+":"+member+":state").Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	return v == "revoked", err
}

// ReplaceInvitations runs under WithInvitations. Delete all indexed links for
// this address or account. The two markers also cover pre-index invitations.
func (s *Sessions) ReplaceInvitations(ctx context.Context, tenant, member, email, keep string, ttl time.Duration) error {
	if ttl <= 0 || tenant == "" || email == "" {
		return domain.ErrUnavailable
	}
	base := s.prefix + "member_invite:"
	index := base + "pending:" + tenant
	tokens, err := s.client.ZRange(ctx, index, 0, -1).Result()
	if err != nil {
		return err
	}
	var remove []string
	for len(tokens) > 0 {
		n := min(len(tokens), 256)
		keys := make([]string, n)
		for i, token := range tokens[:n] {
			keys[i] = base + "token:" + token
		}
		values, err := s.client.MGet(ctx, keys...).Result()
		if err != nil {
			return err
		}
		for i, raw := range values {
			if tokens[i] == keep {
				continue
			}
			var v domain.Invitation
			text, _ := raw.(string)
			if raw == nil || json.Unmarshal([]byte(text), &v) == nil && v.WorkspaceID == tenant && (strings.EqualFold(v.Email, email) || member != "" && v.AccountID == member) {
				remove = append(remove, tokens[i])
			}
		}
		tokens = tokens[n:]
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err = s.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		if member != "" {
			subject := tenant + ":" + member
			state := base + "subject:" + subject + ":state"
			if keep == "" {
				p.Eval(ctx, `local ttl=redis.call("PTTL",KEYS[1])
if ttl<=0 then ttl=ARGV[1] end
return redis.call("SET",KEYS[1],"revoked","PX",ttl)`, []string{state}, ttl.Milliseconds())
			} else {
				p.Set(ctx, state, keep, ttl)
			}
			p.Set(ctx, base+"unindexed_revoked:"+subject, "1", ttl)
		}
		for _, token := range remove {
			p.Del(ctx, base+"token:"+token)
			p.ZRem(ctx, index, token)
		}
		return nil
	})
	return err
}

func (s *Sessions) QueueMemberRemoval(ctx context.Context, tenant, member string) error {
	task, err := json.Marshal(map[string]any{
		"task_id": uuid.NewString(), "workspace_id": tenant, "member_id": member, "retry_count": 0,
		"created_at": time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00"),
		"source":     "workspace_member_removed", "type": "sync_member_deletion_from_workspace",
	})
	if err != nil {
		return err
	}
	return s.client.LPush(ctx, s.prefix+"enterprise:member:sync:queue", task).Err()
}

func (s *Sessions) InvalidateBilling(ctx context.Context, tenant string) error {
	return s.client.Del(ctx, s.prefix+"tenant:"+tenant+":billing_info").Err()
}
