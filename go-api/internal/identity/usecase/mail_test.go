package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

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

type innerDelivery struct {
	calls int
	html  string
}

func (s *innerDelivery) SendMany(_ context.Context, id string, to []string, subject, html string) error {
	if id != "id" || len(to) != 2 || subject != "Alert" {
		return errors.New("wrong envelope")
	}
	s.calls++
	s.html = html
	return nil
}

func TestInnerMailDelivery(t *testing.T) {
	ctx := t.Context()
	sink := &innerDelivery{}
	c := Console{InnerMail: sink}
	item := domain.AccountMail{ID: "id", Inner: &domain.InnerMail{Subject: "Alert", To: []string{"a@example.org", "b@example.org"}, Body: "first\r\nsecond\r\n"}}
	if err := c.deliverAccountMail(ctx, item); err != nil || sink.html != "first\nsecond" {
		t.Fatal(err, sink.html)
	}
	item.Inner.Body = "Hi {{name}}!"
	item.Inner.Substitutions = map[string]any{"name": "李"}
	if err := c.deliverAccountMail(ctx, item); err == nil || sink.calls != 1 {
		t.Fatal("delivered unrendered message")
	}
	c.RenderMail = func(render context.Context, src string, inputs map[string]any) (string, error) {
		until, ok := render.Deadline()
		if !ok || time.Until(until) > 3*time.Second || src != "Hi {{name}}!" || inputs["name"] != "李" {
			t.Fatal("unbounded or incorrect request")
		}
		return "Hi 李!", nil
	}
	if err := c.deliverAccountMail(ctx, item); err != nil || sink.html != "Hi 李!" || sink.calls != 2 {
		t.Fatal(err, sink.html)
	}
	c.Config.MailTemplatingTimeout = time.Nanosecond
	c.RenderMail = func(render context.Context, _ string, _ map[string]any) (string, error) {
		<-render.Done()
		return "", render.Err()
	}
	if err := c.deliverAccountMail(ctx, item); !errors.Is(err, context.DeadlineExceeded) || sink.calls != 2 {
		t.Fatal(err)
	}
	c.Config.MailTemplatingMode = "disabled"
	if err := c.deliverAccountMail(ctx, item); err != nil || sink.html != item.Inner.Body || sink.calls != 3 {
		t.Fatal(err, sink.html)
	}
}
