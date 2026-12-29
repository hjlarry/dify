package repo

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func queueMemberRevokes(ctx context.Context, q *sqlc.Queries, tenant string, spaces []sqlc.LockMembershipSpacesRow, accounts []string, reason string) error {
	if len(accounts) == 0 && reason != "workspace_rbac_role_changed" {
		return domain.ErrUnavailable
	}
	subjects := make([]string, len(accounts))
	for i, id := range accounts {
		subjects[i] = "dify-account:" + id
	}
	for _, space := range spaces {

		err := spaceaccess.Queue(ctx, q, tenant, spaceaccess.Space{ID: space.ID, Remote: space.Remote, ResourceVersion: space.ResourceVersion, KnowledgeSpaceRevision: space.KnowledgeSpaceRevision}, "interactive", subjects, reason)
		if errors.Is(err, spaceaccess.ErrInconsistent) {
			return domain.ErrUnavailable
		}
		if err != nil {
			return err
		}
	}
	return nil
}
