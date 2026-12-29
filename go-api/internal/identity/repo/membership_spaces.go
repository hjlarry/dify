package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Dify owns the workspace authorization versions. The external KnowledgeFS
// service consumes them in signed grants. Call inside the membership transaction
// after locking the tenant. A missing version must roll back the whole change.
func advanceMembership(ctx context.Context, q *sqlc.Queries, tenant string) ([]sqlc.LockMembershipSpacesRow, error) {
	key := "dify-kfs-greenfield-activation:" + tenant
	anchor := uuid.NewSHA1(uuid.NameSpaceURL, []byte(key)).String()
	spaces, err := q.LockMembershipSpaces(ctx, sqlc.LockMembershipSpacesParams{Tenant: tenant, Anchor: anchor, ProvisioningKey: key})
	if err != nil || len(spaces) == 0 {
		return spaces, err
	}
	ids := make([]string, len(spaces))
	for i, space := range spaces {
		ids[i] = space.ID
	}
	n, err := q.AdvanceMembershipEpochs(ctx, sqlc.AdvanceMembershipEpochsParams{Tenant: tenant, Controls: ids})
	if err != nil {
		return nil, err
	}
	if n != int64(len(ids)) {
		return nil, domain.ErrUnavailable
	}
	return spaces, nil
}
