package transport_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const deletionPath = "/console/api/account/delete"
const deletionVerify = deletionPath + "/verify"

type deletionBilling struct {
	commercial.CommunityPorts
	removed         []string
	email, feedback string
	failure         error
}

func (b *deletionBilling) DeleteAccount(_ context.Context, account string) error {
	b.removed = append(b.removed, account)
	return b.failure
}
func (b *deletionBilling) AccountDeletionFeedback(_ context.Context, email, feedback string) error {
	b.email, b.feedback = email, feedback
	return b.failure
}

type deletionReceipt struct {
	domain.Sessions
	cancel context.CancelFunc
	retry  time.Duration
}

func (r *deletionReceipt) SettleAccountDeletion(ctx context.Context, j domain.AccountDeletion, retry time.Duration) error {
	defer r.cancel()
	r.retry = retry
	return r.Sessions.SettleAccountDeletion(ctx, j, retry)
}

func (f *consoleFixture) setupEdition(edition string) cookies {
	f.t.Helper()
	jar := f.setup()
	if f.auth.Config.Edition != edition {
		f.auth.Config.Edition = edition
		jar = collect(f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200))
	}
	return jar
}

func (f *consoleFixture) deletionProof(jar cookies) domain.EmailToken {
	f.t.Helper()
	f.auth.Config.DeletionTTL = 5 * time.Minute
	token := payload(f.expect("GET", deletionVerify, "", jar, 200))["data"].(string)
	p, err := f.auth.Sessions.ReadEmailToken(f.t.Context(), "account_deletion", token)
	if err != nil || p.Account == nil || len(p.Code) != 6 {
		f.t.Fatal(err)
	}
	if m := f.readMail(); m.To != p.Email || m.Token != p.Token || !strings.Contains(m.HTML, p.Code) {
		f.t.Fatal(m.To)
	}
	return p
}

func (f *consoleFixture) runDeletion() time.Duration {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 4*time.Second)
	defer cancel()
	receipt := &deletionReceipt{Sessions: f.auth.Sessions, cancel: cancel}
	f.auth.Sessions = receipt
	defer func() { f.auth.Sessions = receipt.Sessions }()
	if err := f.auth.RunAccountDeletion(ctx, slog.Default()); !errors.Is(err, context.Canceled) {
		f.t.Fatal(err)
	}
	return receipt.retry
}

func TestAccountDeletionJourney(t *testing.T) {
	for _, edition := range []string{"COMMUNITY", "CLOUD", "ENTERPRISE"} {
		t.Run(edition, func(t *testing.T) {
			f := mailFixture(t)
			jar := f.setupEdition(edition)
			billing := &deletionBilling{}
			f.auth.SaaS = billing
			proof := f.deletionProof(jar)
			f.expect("GET", deletionVerify, "", jar, 429)
			f.expect("POST", deletionPath, `{}`, jar, 422)
			if v := payload(f.expect("POST", deletionPath, proofBody(proof, "wrong"), jar, 400)); v["code"] != "invalid_account_deletion_code" {
				t.Fatal(v)
			}
			ctx := t.Context()
			if err := f.auth.RequestDeletion(ctx, uuid.NewString(), proof.Token, proof.Code); err == nil {
				t.Fatal("accepted challenge for another user")
			}
			if edition == "ENTERPRISE" {
				pgtest.Exec(t, f.db, `insert into tenants(id,name,status)values('00000000-0000-4000-8000-000000000012','Old workspace','archive')`)
				pgtest.Exec(t, f.db, `insert into tenant_account_joins(tenant_id,account_id,role,current)values('00000000-0000-4000-8000-000000000012',$1,'normal',false)`, *proof.Account)
			}
			body := fmt.Sprintf(`{"token":%q,"code":%q}`, proof.Token, proof.Code)
			f.expect("POST", deletionPath, body, jar, 200)
			f.expect("POST", deletionPath, body, jar, 400)
			if len(billing.removed) != 0 {
				t.Fatal("synchronous billing")
			}
			if retry := f.runDeletion(); retry != 0 {
				t.Fatal(retry)
			}
			if m := f.readMail(); m.To != proof.Email || m.Token != "" || strings.Contains(m.HTML, proof.Code) {
				t.Fatal(m.To)
			}
			if edition == "CLOUD" {
				if len(billing.removed) != 1 || billing.removed[0] != *proof.Account {
					t.Fatal(billing.removed)
				}
			} else if len(billing.removed) != 0 {
				t.Fatal(billing.removed)
			}
			events, _ := f.redis.List("isolated:enterprise:member:sync:queue")
			if edition == "ENTERPRISE" {
				if len(events) != 2 {
					t.Fatal(events)
				}
			} else if len(events) != 0 {
				t.Fatal(events)
			}
			if _, err := f.auth.Accounts.Profile(ctx, *proof.Account); err != nil {
				t.Fatal("local account deleted", err)
			}
			if _, ok, err := f.auth.Sessions.ClaimAccountDeletion(ctx); ok || err != nil {
				t.Fatal(ok, err)
			}
		})
	}
}

func TestAccountDeletionSafety(t *testing.T) {
	for _, scenario := range []string{"stale", "expired", "billing", "rebound"} {
		t.Run(scenario, func(t *testing.T) {
			f := mailFixture(t)
			jar := f.setupEdition("CLOUD")
			billing := &deletionBilling{failure: errors.New("failed")}
			f.auth.SaaS = billing
			p := f.deletionProof(jar)
			body := proofBody(p, p.Code)
			rebind := func() { pgtest.Exec(t, f.db, `update accounts set email='new@example.org' where id=$1`, *p.Account) }
			switch scenario {
			case "expired":
				f.redis.FastForward(6 * time.Minute)
			case "stale":
				rebind()
			case "billing", "rebound":
				f.expect("POST", deletionPath, body, jar, 200)
				if scenario == "rebound" {
					rebind()
				}
				retry := f.runDeletion()
				if scenario == "billing" {
					if retry != 5*time.Second || len(billing.removed) != 1 {
						t.Fatal(retry, billing.removed)
					}
				} else if retry != 0 || len(billing.removed) != 0 {
					t.Fatal(retry, billing.removed)
				}
			}
			f.expect("POST", deletionPath, body, jar, 400)
			if _, ok, err := f.auth.Sessions.ClaimAccountMail(t.Context()); err != nil || ok {
				t.Fatal(err, ok)
			}
		})
	}
}

func TestAccountDeletionFeedback(t *testing.T) {
	f := fixture(t)
	const feedback = deletionPath + "/feedback"
	const body = `{"email":"a+test@example.org","feedback":"已迁移"}`
	f.expect("POST", feedback, body, nil, 401)
	f.setup()
	b := &deletionBilling{}
	f.auth.SaaS = b
	f.expect("POST", feedback, `{"email":"bad","feedback":"x"}`, nil, 422)
	f.expect("POST", feedback, body, nil, 200)
	if b.email != "a+test@example.org" || b.feedback != "已迁移" {
		t.Fatal(b.email, b.feedback)
	}
}
