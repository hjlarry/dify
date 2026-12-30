package repo

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Sessions) accessQueue() db.DeliveryQueue {
	return db.DeliveryQueue{Cache: s.client, Prefix: s.prefix + "go:resource_access"}
}

func (s *Sessions) QueueAccessSync(ctx context.Context, j domain.AccessSync) error {
	if !j.Valid() {
		return domain.ErrUnavailable
	}
	return deliveryError(s.accessQueue().Enqueue(ctx, j.ID, j, 7*24*time.Hour))
}
func (s *Sessions) ClaimAccessSync(ctx context.Context) (domain.AccessSync, bool, error) {
	var j domain.AccessSync
	lease, err := s.accessQueue().Claim(ctx, &j, func(id string) bool { return j.ID == id && j.Valid() })
	if err != nil {
		return domain.AccessSync{}, false, deliveryError(err)
	}
	j.Lease = lease
	return j, lease != "", nil
}
func (s *Sessions) SettleAccessSync(ctx context.Context, j domain.AccessSync, retry time.Duration) error {
	if retry > 0 && !j.Valid() {
		return domain.ErrUnavailable
	}
	return deliveryError(s.accessQueue().Settle(ctx, j.ID, j.Lease, j, retry))
}

func (s *Store) AccessSyncPage(ctx context.Context, j domain.AccessSync, limit int32) ([]string, error) {
	q := sqlc.New(s.pool)
	if j.Resource != "" {
		return q.AccessSyncMemberIDs(ctx, sqlc.AccessSyncMemberIDsParams{Kind: j.Kind, Tenant: j.Tenant, Resource: j.Resource, CursorID: j.After, PageSize: limit})
	}
	return q.AccessSyncResourceIDs(ctx, sqlc.AccessSyncResourceIDsParams{Kind: j.Kind, Tenant: j.Tenant, Member: j.Member, Membership: j.Join, CursorID: j.After, PageSize: limit})
}

func (s *Store) MembershipForSync(ctx context.Context, tenant, operator, member string) (domain.MemberTarget, error) {
	q := sqlc.New(s.pool)
	if operator == "" {
		var err error
		operator, err = q.FindAPIOwner(ctx, tenant)
		if err != nil {
			return domain.MemberTarget{}, notFound(err, domain.ErrMemberMissing)
		}
	}
	return memberTarget(ctx, q, tenant, operator, member)
}
