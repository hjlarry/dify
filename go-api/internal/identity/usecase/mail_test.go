package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type deliverySessions struct {
	domain.Sessions
	invitation domain.Invitation
	err        error
}

func (s *deliverySessions) Invitation(_ context.Context, q domain.InviteLookup) (domain.Invitation, error) {
	if q.Email != s.invitation.Email || q.Token != s.invitation.Token {
		return domain.Invitation{}, domain.ErrInvite
	}
	return s.invitation, s.err
}

type deliveryAccounts struct{ domain.AccountStore }

func (deliveryAccounts) InvitationDetails(_ context.Context, i domain.Invitation) (domain.Invitation, error) {
	return i, nil
}

type captureDelivery struct{ sent int }

func (c *captureDelivery) Send(context.Context, string, string, string, string) error {
	c.sent++
	return nil
}

func TestAccountMailRevoked(t *testing.T) {
	i := domain.Invitation{Email: "guest@example.org", Token: "active"}
	sessions := &deliverySessions{invitation: i}
	sender := &captureDelivery{}
	c := Console{Sessions: sessions, Accounts: deliveryAccounts{}, Mail: sender}
	m := domain.AccountMail{To: i.Email, Invitation: "superseded"}
	ctx := t.Context()
	if err := c.deliverAccountMail(ctx, m); err != nil || sender.sent != 0 {
		t.Fatal(err, sender.sent)
	}
	m.Invitation = i.Token
	sessions.invitation.MembershipUsed = true
	if err := c.deliverAccountMail(ctx, m); err != nil || sender.sent != 0 {
		t.Fatal(err, sender.sent)
	}
	sessions.invitation.MembershipUsed = false
	sessions.err = domain.ErrUnavailable
	if err := c.deliverAccountMail(ctx, m); !errors.Is(err, domain.ErrUnavailable) || sender.sent != 0 {
		t.Fatal(err, sender.sent)
	}
	sessions.err = nil
	if err := c.deliverAccountMail(ctx, m); err != nil || sender.sent != 1 {
		t.Fatal(err, sender.sent)
	}
}
