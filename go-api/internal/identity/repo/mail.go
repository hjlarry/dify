package repo

import (
	"context"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func (s *Sessions) mailQueue() db.DeliveryQueue {
	return db.DeliveryQueue{Cache: s.client, Prefix: s.prefix + "go:account_mail"}
}
func validMail(m domain.AccountMail) bool {
	if m.Inner != nil {
		return len(m.Inner.To) > 0 && m.Export == nil && m.To == "" && m.Token == "" && m.Invitation == ""
	}
	if n := m.Export; n != nil {
		return n.Account != "" && !n.Expires.IsZero() && strings.HasPrefix(n.Path, "/log-exports/") && m.Token == "" && m.Invitation == ""
	}
	return m.To != "" && m.Subject != "" && m.HTML != ""
}

func (s *Sessions) stageMail(ctx context.Context, p redis.Pipeliner, m domain.AccountMail, ttl time.Duration) error {
	if !validMail(m) {
		return domain.ErrUnavailable
	}
	return deliveryError(s.mailQueue().Stage(ctx, p, m.ID, m, ttl))
}
func (s *Sessions) QueueAccountMail(ctx context.Context, m domain.AccountMail, ttl time.Duration) error {
	if !validMail(m) {
		return domain.ErrUnavailable
	}
	return deliveryError(s.mailQueue().Enqueue(ctx, m.ID, m, ttl))
}
func (s *Sessions) ClaimAccountMail(ctx context.Context) (domain.AccountMail, bool, error) {
	var m domain.AccountMail
	lease, err := s.mailQueue().Claim(ctx, &m, func(id string) bool { return m.ID == id && validMail(m) })
	if err != nil {
		return domain.AccountMail{}, false, deliveryError(err)
	}
	m.Lease = lease
	return m, lease != "", nil
}
func (s *Sessions) SettleAccountMail(ctx context.Context, m domain.AccountMail, retry time.Duration) error {
	if retry > 0 {
		m.Attempts++
	}
	return deliveryError(s.mailQueue().Settle(ctx, m.ID, m.Lease, m, retry))
}
