package repo

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// PendingInvitations reads only indexed links, newest expiry first. Batch the
// token, consumption flag and subject state reads for large workspaces.
func (s *Sessions) PendingInvitations(ctx context.Context, tenant string) ([]domain.PendingInvitation, error) {
	if s.client == nil {
		return nil, domain.ErrUnavailable
	}
	base := s.prefix + "member_invite:"
	now := float64(time.Now().UnixMicro()) / 1e6
	entries, err := s.client.ZRevRangeByScoreWithScores(ctx, base+"pending:"+tenant, &redis.ZRangeBy{Min: "(" + strconv.FormatFloat(now, 'f', 6, 64), Max: "+inf"}).Result()
	if err != nil {
		return nil, err
	}
	out := []domain.PendingInvitation{}
	seen := map[string]bool{}
	for len(entries) > 0 {
		n := min(len(entries), 256)
		batch := entries[:n]
		entries = entries[n:]
		keys := make([]string, 0, n*2)
		for _, entry := range batch {
			token, _ := entry.Member.(string)
			key := base + "token:" + token
			keys = append(keys, key, key+":membership_used")
		}
		values, err := s.client.MGet(ctx, keys...).Result()
		if err != nil {
			return nil, err
		}
		states := make([]string, 0, n)
		invites := make([]domain.Invitation, 0, n)
		expires := make([]time.Time, 0, n)
		for i, entry := range batch {
			raw, _ := values[i*2].(string)
			var v domain.Invitation
			if values[2*i+1] != nil || json.Unmarshal([]byte(raw), &v) != nil || v.WorkspaceID != tenant || uuid.Validate(v.AccountID) != nil || v.Email == "" || v.Role != v.MembershipRole() {
				continue
			}
			v.Token, _ = entry.Member.(string)
			if v.Token == "" || len(v.Token) > 255 || entry.Score >= 253402300800 {
				continue
			}
			states = append(states, base+"subject:"+tenant+":"+v.AccountID+":state")
			invites = append(invites, v)
			expires = append(expires, time.UnixMicro(int64(math.Round(entry.Score*1e6))).UTC())
		}
		if len(states) == 0 {
			continue
		}
		values, err = s.client.MGet(ctx, states...).Result()
		if err != nil {
			return nil, err
		}
		for i, v := range invites {
			email := strings.ToLower(v.Email)
			if seen[email] || values[i] != nil && values[i] != v.Token {
				continue
			}
			seen[email] = true
			out = append(out, domain.PendingInvitation{AccountID: v.AccountID, Email: v.Email, Role: v.Role, Expires: expires[i]})
		}
	}
	return out, nil
}
