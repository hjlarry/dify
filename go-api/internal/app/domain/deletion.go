package domain

import (
	"context"
	"errors"
)

var ErrDeletionExpired = errors.New("application cleanup lease expired")

type Deletion struct {
	Tenant, App, Lease, UploadsAfter string
	Attempt                          int
}

type Deletions interface {
	ClaimDeletion(context.Context) (Deletion, error)
	ReleaseDeletion(context.Context, Deletion, int) error
}
