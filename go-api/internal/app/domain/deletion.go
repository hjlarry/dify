package domain

import (
	"context"
	"errors"
)

var ErrDeletionExpired = errors.New("application cleanup lease expired")

type Deletion struct {
	Tenant, App, Lease string
	Attempt            int
}

type Deletions interface {
	ClaimNetworkCleanup(context.Context) (Deletion, error)
	SettleNetworkCleanup(ctx context.Context, job Deletion, retrySeconds int32) error
	PurgeArchivedAgents(context.Context) (int64, error)
	OwnsTraceFiles(context.Context, Deletion) (bool, error)
	FinishDeletion(context.Context, Deletion) (bool, error)
	CleanDeletionData(context.Context, Deletion) (bool, error)
	CleanDeletionFiles(context.Context, Deletion, func(context.Context, string) error) (int, error)
	ClaimDeletion(context.Context) (Deletion, error)
	ReleaseDeletion(context.Context, Deletion, int) error
}
