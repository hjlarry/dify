package repo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/redis/go-redis/v9"
)

func (s *Sessions) Invitation(ctx context.Context, lookup domain.InviteLookup) (domain.Invitation, error) {
	var i domain.Invitation
	if s.client == nil {
		return i, domain.ErrUnavailable
	}
	if lookup.Token == "" || len(lookup.Token) > 255 {
		return i, domain.ErrInvite
	}
	source := s.prefix + "member_invite:token:" + lookup.Token
	legacy := lookup.WorkspaceID != "" && lookup.Email != ""
	if legacy {
		source = fmt.Sprintf("%smember_invite_token:%s, %x:%s", s.prefix, lookup.WorkspaceID, sha256.Sum256([]byte(lookup.Email)), lookup.Token)
	}
	data, err := s.client.Get(ctx, source).Bytes()
	if errors.Is(err, redis.Nil) && legacy && strings.ToLower(lookup.Email) != lookup.Email {
		lookup.Email = strings.ToLower(lookup.Email)
		return s.Invitation(ctx, lookup)
	}
	if errors.Is(err, redis.Nil) {
		return i, domain.ErrInvite
	}
	if err != nil {
		return i, err
	}
	if legacy {
		i.AccountID, i.WorkspaceID, i.Email = string(data), lookup.WorkspaceID, lookup.Email
	} else if json.Unmarshal(data, &i) != nil {
		return i, domain.ErrInvite
	}
	if uuid.Validate(i.AccountID) != nil || uuid.Validate(i.WorkspaceID) != nil || i.Email == "" {
		return i, domain.ErrInvite
	}
	if lookup.Email != "" && !strings.EqualFold(i.Email, lookup.Email) || lookup.WorkspaceID != "" && lookup.WorkspaceID != i.WorkspaceID {
		return i, domain.ErrInvite
	}
	i.Source, i.Token = source, lookup.Token
	key := i.WorkspaceID + ":" + i.AccountID
	state, err := s.client.Get(ctx, s.prefix+"member_invite:subject:"+key+":state").Result()
	if err == nil && state != lookup.Token {
		return i, domain.ErrInvite
	}
	if err != nil && !errors.Is(err, redis.Nil) {
		return i, err
	}
	revoked, err := s.client.Exists(ctx, s.prefix+"member_invite:unindexed_revoked:"+key).Result()
	if err != nil {
		return i, err
	}
	if revoked != 0 {
		_, err = s.client.ZScore(ctx, s.prefix+"member_invite:pending:"+i.WorkspaceID, lookup.Token).Result()
		if errors.Is(err, redis.Nil) {
			return i, domain.ErrInvite
		}
		if err != nil {
			return i, err
		}
	}
	used, err := s.client.Exists(ctx, s.prefix+"member_invite:token:"+lookup.Token+":membership_used").Result()
	i.MembershipUsed = used > 0
	return i, err
}

func (s *Sessions) Claim(ctx context.Context, i domain.Invitation) (domain.Invitation, error) {
	ttl, err := s.client.PTTL(ctx, i.Source).Result()
	if err != nil {
		return i, err
	}
	if ttl <= 0 {
		return i, domain.ErrInvite
	}
	i.Claim = "claim:" + uuid.NewString()
	taken, err := s.client.SetNX(ctx, s.prefix+"member_invite:token:"+i.Token+":acceptance_claim", i.Claim, ttl).Result()
	if err != nil {
		return i, err
	}
	if !taken {
		return i, domain.ErrInvite
	}
	return i, nil
}

var finishInvite = redis.NewScript(`
if redis.call("GET",KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[2] == "commit" then
    redis.call("DEL",KEYS[2])
    redis.call("ZREM",KEYS[3],ARGV[3])
    if redis.call("GET",KEYS[4]) == ARGV[3] then
        redis.call("SET",KEYS[4],"revoked","KEEPTTL")
    end
end
return redis.call("DEL",KEYS[1])`)

func (s *Sessions) FinishClaim(ctx context.Context, i domain.Invitation, commit bool) error {
	action := "retry"
	if commit {
		action = "commit"
	}
	keys := []string{s.prefix + "member_invite:token:" + i.Token + ":acceptance_claim", i.Source,
		s.prefix + "member_invite:pending:" + i.WorkspaceID, s.prefix + "member_invite:subject:" + i.WorkspaceID + ":" + i.AccountID + ":state"}
	return finishInvite.Run(ctx, s.client, keys, i.Claim, action, i.Token).Err()
}

func (s *Store) InvitationDetails(ctx context.Context, i domain.Invitation) (domain.Invitation, error) {
	if s.pool == nil {
		return i, domain.ErrUnavailable
	}
	row, err := sqlc.New(s.pool).InvitationDetails(ctx, sqlc.InvitationDetailsParams{Tenant: i.WorkspaceID, Account: i.AccountID, Email: i.Email})
	if err != nil {
		return i, notFound(err, domain.ErrInvite)
	}
	i.WorkspaceName, i.Joined, i.Status = row.Name, row.Joined, row.Status
	return i, nil
}

func (s *Store) Activate(ctx context.Context, i domain.Invitation, cmd domain.Activation, limit int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New(tx)
	if _, err = q.LockInvitedWorkspace(ctx, i.WorkspaceID); err != nil {
		return notFound(err, domain.ErrInvite)
	}
	if _, err = q.LockAccount(ctx, i.AccountID); err != nil {
		return notFound(err, domain.ErrInvite)
	}
	row, err := q.InvitationDetails(ctx, sqlc.InvitationDetailsParams{Tenant: i.WorkspaceID, Account: i.AccountID, Email: i.Email})
	if err != nil {
		return notFound(err, domain.ErrInvite)
	}
	if !row.Joined {
		if i.MembershipUsed {
			return domain.ErrInvite
		}
		if limit >= 0 {
			count, err := q.CountMembers(ctx, i.WorkspaceID)
			if err != nil {
				return err
			}
			if count >= limit {
				return domain.ErrInviteFull
			}
		}
		err = q.AcceptMembership(ctx, sqlc.AcceptMembershipParams{Tenant: i.WorkspaceID, Account: i.AccountID, Role: i.MembershipRole()})
		if err != nil {
			return err
		}
		if _, err = advanceMembership(ctx, q, i.WorkspaceID); err != nil {
			return err
		}
	}
	act := sqlc.ActivateAccountParams{Account: i.AccountID, Email: i.Email}
	if i.SetupRequired() {
		act.Name = &cmd.Name
		act.Language = &cmd.Language
		act.Zone = &cmd.Zone
	}
	n, err := q.ActivateAccount(ctx, act)
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrInvite
	}
	if _, err = selectWorkspace(ctx, q, i.AccountID, i.WorkspaceID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			return err
		}
		return errors.Join(domain.ErrCommitUncertain, err)
	}
	return nil
}

func (s *Store) InviteAccount(ctx context.Context, tenant, email string) (domain.InviteAccount, error) {
	return inviteAccount(ctx, sqlc.New(s.pool), tenant, email)
}
func inviteAccount(ctx context.Context, q *sqlc.Queries, tenant, email string) (domain.InviteAccount, error) {
	a, err := q.InviteAccount(ctx, sqlc.InviteAccountParams{Tenant: tenant, Email: email, Normalized: domain.NormalizedEmail(email)})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.InviteAccount{}, nil
	}
	return domain.InviteAccount{ID: a.ID, Email: a.Email, Status: a.Status, Language: a.Language, Role: a.Role}, err
}
