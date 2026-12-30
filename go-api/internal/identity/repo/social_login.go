package repo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SocialAccount(ctx context.Context, provider, subject string) (domain.LoginAccount, error) {
	row, err := sqlc.New(s.pool).SocialAccount(ctx, sqlc.SocialAccountParams{Provider: provider, Subject: subject})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.LoginAccount{}, nil
	}
	return domain.LoginAccount{ID: row.Account, Name: row.Name, Email: row.Email, Status: row.Status}, err
}

func (s *Store) LinkSocialAccount(ctx context.Context, a domain.LoginAccount, provider, subject string) error {
	n, err := sqlc.New(s.pool).LinkSocialAccount(ctx, sqlc.LinkSocialAccountParams{
		ID: uuid.NewString(), Provider: provider, Subject: subject, Account: a.ID, Email: a.Email})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return domain.ErrSocialClaim
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrAccountMissing
	}
	return nil
}

// Use the exact Redis names and acquisition order of 1.21.1 so both
// backends serialize claims for a provider identity and normalized email.
func socialKey(parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "oauth:account-claim:" + hex.EncodeToString(digest[:])
}

func (s *Sessions) WithSocialIdentity(ctx context.Context, provider, subject, email string, action domain.SocialClaim) error {
	keys := []string{socialKey("identity", provider, subject), socialKey("email", domain.NormalizedEmail(strings.TrimSpace(email)))}
	slices.Sort(keys)
	return s.withSocialClaim(ctx, keys, action)
}

func (s *Sessions) WithSocialAccount(ctx context.Context, id string, action domain.SocialClaim) error {
	return s.withSocialClaim(ctx, []string{socialKey("account", id)}, action)
}

func (s *Sessions) withSocialClaim(ctx context.Context, keys []string, action domain.SocialClaim) error {
	var leases []*db.Lease
	for _, key := range keys {
		deadline := time.Now().Add(10 * time.Second)
		for {
			lease, err := db.TryLease(ctx, s.client, s.prefix+key, time.Minute)
			if err != nil {
				return domain.ErrSocialClaim
			}
			if lease != nil {
				defer lease.Release()
				leases = append(leases, lease)
				ctx = lease.Context
				break
			}
			if !time.Now().Before(deadline) {
				return domain.ErrSocialClaim
			}
			select {
			case <-ctx.Done():
				return domain.ErrSocialClaim
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return action(ctx, func() error {
		for _, lease := range leases {
			if !lease.Renew() {
				return domain.ErrSocialClaim
			}
		}
		return nil
	})
}

func (s *Store) CompleteSocialLogin(ctx context.Context, a domain.LoginAccount, provider, subject, ip string, initialize bool) error {
	n, err := sqlc.New(s.pool).CompleteSocialLogin(ctx, sqlc.CompleteSocialLoginParams{Account: a.ID, Email: a.Email, Provider: provider, Subject: subject, Ip: ip, Initialize: initialize})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrSocialClaim
	}
	return nil
}

func (s *Store) RecordEndUserHandoff(ctx context.Context, id string) error {
	return sqlc.New(s.pool).RecordEndUserHandoff(ctx, id)
}
