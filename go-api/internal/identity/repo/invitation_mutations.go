package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

// Use the 1.21.1 admission key across replicas and across the cutover.
// Cancel slow batches on lease loss, and compare the owner before returning.
func (s *Sessions) WithInvitations(ctx context.Context, tenant string, action func(context.Context) error) error {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	key := s.prefix + "workspace_member_invite:" + tenant
	for {
		lease, err := db.TryLease(ctx, s.client, key, time.Minute)
		if err != nil {
			return err
		}
		if lease != nil {
			defer lease.Release()
			err = action(lease.Context)
			if !lease.Renew() {
				return errors.Join(err, domain.ErrMembershipChanged)
			}
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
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
func (s *Sessions) ReplaceInvitations(ctx context.Context, next domain.Invitation, mail *domain.AccountMail, ttl time.Duration) error {
	tenant, member, email, keep := next.WorkspaceID, next.AccountID, next.Email, next.Token
	if keep != "" && (member == "" || next.Role == "" || len(keep) > 255) {
		return domain.ErrInvite
	}
	if mail != nil && (keep == "" || mail.Invitation != keep || mail.To != email) {
		return domain.ErrInvite
	}
	if ttl < time.Millisecond || tenant == "" || email == "" {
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
		if keep != "" {
			data, e := json.Marshal(next)
			if e != nil {
				return e
			}
			now := time.Now()
			p.Set(ctx, base+"token:"+keep, data, ttl)
			p.ZRemRangeByScore(ctx, index, "-inf", strconv.FormatInt(now.Unix(), 10))
			p.ZAdd(ctx, index, redis.Z{Member: keep, Score: float64(now.Add(ttl).UnixMicro()) / 1e6})
			p.Expire(ctx, index, ttl)
			if mail != nil {
				if e = s.stageMail(ctx, p, *mail, ttl); e != nil {
					return e
				}
			}
		}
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
	task, err := memberRemovalTask(tenant, member, "workspace_member_removed")
	if err != nil {
		return err
	}
	return s.client.LPush(ctx, s.prefix+"enterprise:member:sync:queue", task).Err()
}

func memberRemovalTask(tenant, member, source string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"task_id": uuid.NewString(), "workspace_id": tenant, "member_id": member, "retry_count": 0,
		"created_at": time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00"),
		"source":     source, "type": "sync_member_deletion_from_workspace",
	})
}

func (s *Sessions) InvalidateBilling(ctx context.Context, tenant string) error {
	return s.client.Del(ctx, s.prefix+"tenant:"+tenant+":billing_info").Err()
}

// Enterprise consumes these tasks with RPOPLPUSH. The legacy message
// omits "type", which the consumer treats as sync_to_workspace.
func (s *Sessions) QueueWorkspaceSync(ctx context.Context, tenant string) error {
	if uuid.Validate(tenant) != nil || s.client == nil {
		return domain.ErrUnavailable
	}
	task, err := json.Marshal(map[string]any{
		"task_id": uuid.NewString(), "workspace_id": tenant, "source": "tenant_created", "retry_count": 0,
		"created_at": time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00"),
	})
	if err != nil {
		return err
	}
	return s.client.LPush(ctx, s.prefix+"enterprise:workspace:sync:queue", task).Err()
}
