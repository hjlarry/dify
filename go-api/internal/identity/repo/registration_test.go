package repo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestRegistrationProvisioning(t *testing.T) {
	db := pgtest.Open(t)
	root := t.TempDir()
	s := New(db, root)
	ctx := t.Context()
	w := domain.OwnerWorkspace{ID: uuid.NewString(), Name: "New Workspace"}
	in := domain.Registration{ID: uuid.NewString(), Email: "new@example.com", Name: "new", Language: "en-US", Zone: "UTC", IP: "127.0.0.1", Status: "active", Digest: "digest", Salt: "salt", Workspace: &w}
	rejected := errors.New("lost quota lease")
	prepared := false
	w.Prepare = func(context.Context) error { prepared = true; return nil }
	w.BeforeCommit = func(context.Context) error {
		if !prepared {
			t.Fatal("preparation order")
		}
		return rejected
	}
	if err := s.RegisterAccount(ctx, in); !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "privkeys", w.ID, "private.pem")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected key remains: %v", err)
	}
	var n int
	if err := db.QueryRow(ctx, `select (select count(*) from accounts)+(select count(*) from tenants)+(select count(*) from tenant_account_joins)+(select count(*) from tenant_plugin_auto_upgrade_strategies)`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	w.BeforeCommit = nil
	if err := s.RegisterAccount(ctx, in); err != nil {
		t.Fatal(err)
	}
	var public string
	if err := db.QueryRow(ctx, `select t.encrypt_public_key from accounts a join tenant_account_joins j on j.account_id=a.id join tenants t on t.id=j.tenant_id
 where a.id=$1 and t.id=$2 and a.first_workspace_created_at=t.created_at and a.initialized_at is null
 and a.status='active' and a.password='digest' and a.last_login_at is not null and j.role='owner' and not j.current and t.name=$3`, in.ID, w.ID, w.Name).Scan(&public); err != nil {
		t.Fatal(err)
	}
	if _, err := s.keys.Load(ctx, w.ID, false, public); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `select count(*) from tenant_plugin_auto_upgrade_strategies where tenant_id=$1
 and strategy_setting=case when category='model' then 'latest' else 'fix_only' end and upgrade_time_of_day=$2
 and upgrade_mode='exclude' and include_plugins::text='[]' and exclude_plugins::text='[]'`, w.ID, provider.DefaultUpgradeTime(w.ID)).Scan(&n); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	// A collision at exclusive key creation must never unlink a prior key.
	in.ID = uuid.NewString()
	in.Email = "second@example.com"
	if err := s.RegisterAccount(ctx, in); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if _, err := s.keys.Load(ctx, w.ID, false, public); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationConcurrentAliases(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	const attempts = 12
	results := make(chan error, attempts)
	for i := range attempts {
		go func() {
			in := domain.Registration{ID: uuid.NewString(), Email: fmt.Sprintf("wo.rk+%d@googlemail.com", i), Name: "worker", Language: "zh-Hans", Zone: "Asia/Shanghai", IP: "::1", Status: "uninitialized"}
			results <- s.RegisterAccount(ctx, in)
		}()
	}
	created := 0
	for range attempts {
		err := <-results
		if err == nil {
			created++
		} else if !errors.Is(err, domain.ErrNormalizedEmailInUse) {
			t.Error(err)
		}
	}
	var n int
	if err := db.QueryRow(ctx, `select count(*) from accounts where normalized_email='work@gmail.com' and password is null and password_salt is null and initialized_at is null and first_workspace_created_at is null and status='uninitialized' and not exists (select 1 from tenants)`).Scan(&n); err != nil || n != 1 || created != 1 {
		t.Fatal(n, created, err)
	}
}

type registrationTx struct {
	pgx.Tx
	err error
}

func (tx registrationTx) Commit(context.Context) error { return tx.err }
func TestRegistrationCommitFailure(t *testing.T) {
	for _, test := range []struct {
		err     error
		unknown bool
	}{
		{pgx.ErrTxCommitRollback, false}, {&pgconn.PgError{Code: "23505"}, false},
		{context.DeadlineExceeded, true}, {&pgconn.PgError{Code: "57P01"}, true},
	} {
		err := commitRegistration(t.Context(), registrationTx{err: test.err})
		if !errors.Is(err, test.err) || errors.Is(err, domain.ErrCommitUncertain) != test.unknown {
			t.Errorf("%v: %v", test.err, err)
		}
	}
}
