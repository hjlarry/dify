package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Resource jobs walk workspace members. Join jobs walk resources and are
// scoped to a specific membership, even if the same account rejoins later.
type AccessSync struct {
	ID       string `json:"id"`
	Tenant   string `json:"tenant"`
	Actor    string `json:"actor"`
	Kind     string `json:"kind"`
	Resource string `json:"resource,omitempty"`
	Member   string `json:"member,omitempty"`
	Join     string `json:"join,omitempty"`
	After    string `json:"after,omitempty"`
	Attempts int    `json:"attempts"`
	Lease    string `json:"-"`
}

func (j AccessSync) Valid() bool {
	switch j.Kind {
	case "app", "dataset", "agent":
	default:
		return false
	}
	if uuid.Validate(j.Tenant) != nil || uuid.Validate(j.Actor) != nil || j.After != "" && uuid.Validate(j.After) != nil || j.Attempts < 0 {
		return false
	}
	if j.Resource != "" {
		return uuid.Validate(j.Resource) == nil && j.Member == "" && j.Join == ""
	}
	return uuid.Validate(j.Member) == nil && uuid.Validate(j.Join) == nil
}

type AccessQueue interface {
	QueueAccessSync(context.Context, AccessSync) error
	ClaimAccessSync(context.Context) (AccessSync, bool, error)
	SettleAccessSync(context.Context, AccessSync, time.Duration) error
}

type LegacyAgent struct {
	ID, Creator, BackingApp string
}
