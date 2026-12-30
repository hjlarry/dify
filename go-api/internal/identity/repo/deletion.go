package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Sessions) deletionQueue() db.DeliveryQueue {
	return db.DeliveryQueue{Cache: s.client, Prefix: s.prefix + "go:account_deletion"}
}

// Consume the exact challenge verified by the caller in the same Redis
// transaction that publishes the job and Enterprise membership notifications.
func (s *Sessions) QueueAccountDeletion(ctx context.Context, t domain.EmailToken, workspaces []string) error {
	if s.client == nil {
		return domain.ErrUnavailable
	}
	if t.Type != "account_deletion" || t.Account == nil || t.Email == "" || t.Token == "" || t.Snapshot == "" || uuid.Validate(*t.Account) != nil {
		return domain.ErrInvite
	}
	j := domain.AccountDeletion{ID: uuid.NewString(), Account: *t.Account, Email: t.Email}
	key, index := s.prefix+t.Type+":token:"+t.Token, s.tokenIndex(t)
	err := s.client.Watch(ctx, func(tx *redis.Tx) error {
		values, err := tx.MGet(ctx, key, index).Result()
		if err != nil {
			return err
		}
		if values[0] != t.Snapshot || values[1] != t.Token {
			return domain.ErrInvite
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			if err := s.deletionQueue().Stage(ctx, p, j.ID, j, 24*time.Hour); err != nil {
				return deliveryError(err)
			}
			for _, workspace := range workspaces {
				task, err := memberRemovalTask(workspace, j.Account, "account_deleted")
				if err != nil {
					return err
				}
				p.LPush(ctx, s.prefix+"enterprise:member:sync:queue", task)
			}
			p.Del(ctx, key, index)
			return nil
		})
		return err
	}, key, index)
	if errors.Is(err, redis.TxFailedErr) {
		return domain.ErrInvite
	}
	return err
}

func (s *Sessions) ClaimAccountDeletion(ctx context.Context) (domain.AccountDeletion, bool, error) {
	var j domain.AccountDeletion
	lease, err := s.deletionQueue().Claim(ctx, &j, func(id string) bool {
		return id == j.ID && uuid.Validate(j.Account) == nil && j.Email != "" && j.Attempts >= 0 && j.Attempts <= 3
	})
	j.Lease = lease
	return j, lease != "", deliveryError(err)
}

func (s *Sessions) SettleAccountDeletion(ctx context.Context, j domain.AccountDeletion, retry time.Duration) error {
	if retry > 0 {
		j.Attempts++
	}
	return deliveryError(s.deletionQueue().Settle(ctx, j.ID, j.Lease, j, retry))
}

func (s *Store) DeletionMemberships(ctx context.Context, account string) ([]string, error) {
	return sqlc.New(s.pool).AccountDeletionMemberships(ctx, account)
}
