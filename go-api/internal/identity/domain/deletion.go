package domain

import (
	"context"
	"time"
)

type AccountDeletion struct {
	ID       string `json:"id"`
	Account  string `json:"account"`
	Email    string `json:"email"`
	Attempts int    `json:"attempts"`
	Lease    string `json:"-"`
}

type AccountDeletionQueue interface {
	QueueAccountDeletion(context.Context, EmailToken, []string) error
	ClaimAccountDeletion(context.Context) (AccountDeletion, bool, error)
	SettleAccountDeletion(context.Context, AccountDeletion, time.Duration) error
}
