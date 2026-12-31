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
	s.DefaultPluginIDs = []string{"acme/tool"}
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
	if err := db.QueryRow(ctx, `select (select count(*) from accounts)+(select count(*) from tenants)+(select count(*) from tenant_account_joins)+(select count(*) from tenant_plugin_auto_upgrade_strategies)+(select count(*) from go_plugin_defaults)`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	w.BeforeCommit = nil
	if err := s.RegisterAccount(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM go_plugin_defaults WHERE tenant_id=$1 AND plugin_ids=ARRAY['acme/tool']::text[]", w.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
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
	// An existing workspace must be detected before touching its key.
	in.ID = uuid.NewString()
	in.Email = "second@example.com"
	if err := s.RegisterAccount(ctx, in); !errors.Is(err, domain.ErrWorkspaceIDConflict) {
		t.Fatal(err)
	}
	if _, err := s.keys.Load(ctx, w.ID, false, public); err != nil {
		t.Fatal(err)
	}
	// If only the key exists, exclusive creation still protects it.
	w.ID = uuid.NewString()
	previous, err := s.keys.Create(ctx, w.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterAccount(ctx, in); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if _, err := s.keys.Load(ctx, w.ID, false, previous); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM accounts WHERE id=$1)+(SELECT count(*) FROM tenants WHERE id=$2)`, in.ID, w.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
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

func TestProvisionWorkspace(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := New(db, t.TempDir())
	user := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','Case@example.org','uninitialized')`, user)
	if _, err := s.ProvisioningOwner(ctx, "case@example.org"); !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatal("normalized owner", err)
	}
	if id, err := s.ProvisioningOwner(ctx, "Case@example.org"); err != nil || id != user {
		t.Fatal(id, err)
	}
	input := domain.OwnerWorkspace{ID: uuid.NewString(), Name: "用户空间"}
	if _, err := s.ProvisionWorkspace(ctx, uuid.NewString(), input); !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatal(err)
	}
	type result struct {
		v   domain.ProvisionedWorkspace
		err error
	}
	replies := make(chan result, 8)
	for range cap(replies) {
		go func() { v, err := s.ProvisionWorkspace(ctx, user, input); replies <- result{v, err} }()
	}
	var workspace domain.ProvisionedWorkspace
	for range cap(replies) {
		r := <-replies
		if errors.Is(r.err, domain.ErrWorkspaceIDConflict) {
			continue
		}
		if r.err != nil || workspace.ID != "" {
			t.Fatal("duplicate creation", r.err)
		}
		workspace = r.v
	}
	if workspace.ID != input.ID || workspace.Name != input.Name || workspace.Plan != "basic" || workspace.Status != "normal" || workspace.Created.IsZero() || workspace.Updated.IsZero() {
		t.Fatal("wrong workspace")
	}
	if _, err := s.keys.Load(ctx, workspace.ID, false, workspace.PublicKey); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM accounts a JOIN tenant_account_joins j ON a.id=j.account_id WHERE j.tenant_id=$1 AND j.role='owner' AND NOT j.current AND a.status='active' AND a.initialized_at IS NOT NULL AND a.first_workspace_created_at IS NOT NULL`, input.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	out, err := s.ProvisionWorkspace(ctx, "", domain.OwnerWorkspace{ID: uuid.NewString(), Name: "No owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.keys.Load(ctx, out.ID, false, out.PublicKey); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM tenant_plugin_auto_upgrade_strategies WHERE tenant_id=$1 AND NOT EXISTS (SELECT 1 FROM tenant_account_joins WHERE tenant_id=$1)`, out.ID).Scan(&n); err != nil || n != 6 {
		t.Fatal(n, err)
	}
}

func TestWorkspacePluginQueue(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := New(db, t.TempDir())
	s.DefaultPluginIDs = []string{"acme/llm", "acme/tools"}
	setup := domain.Installation{AccountID: uuid.NewString(), TenantID: uuid.NewString(), InstanceID: uuid.NewString(), Name: "Owner", Email: "owner@example.org", Language: "en-US", Zone: "UTC", IP: "127.0.0.1", Digest: "digest", Salt: "salt"}
	if err := s.Install(ctx, setup); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(ctx, setup); !errors.Is(err, domain.ErrSetupDone) {
		t.Fatal(err)
	}
	assert := func(n int) {
		t.Helper()
		var all, matching int
		if err := db.QueryRow(ctx, "SELECT count(*),count(*) FILTER(WHERE plugin_ids=ARRAY['acme/llm','acme/tools']::text[] AND task_id IS NULL AND attempt=0 AND lease IS NULL) FROM go_plugin_defaults").Scan(&all, &matching); err != nil || all != n || matching != n {
			t.Fatal(all, matching, err)
		}
	}
	assert(1)
	extra := domain.OwnerWorkspace{ID: uuid.NewString(), Name: "Other"}
	if _, err := s.ProvisionWorkspace(ctx, setup.AccountID, extra); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProvisionWorkspace(ctx, setup.AccountID, extra); !errors.Is(err, domain.ErrWorkspaceIDConflict) {
		t.Fatal(err)
	}
	assert(2)
	s.DefaultPluginIDs = nil
	if _, err := s.ProvisionWorkspace(ctx, setup.AccountID, domain.OwnerWorkspace{ID: uuid.NewString(), Name: "Blank"}); err != nil {
		t.Fatal(err)
	}
	assert(2)
	pgtest.Exec(t, db, "DELETE FROM tenants WHERE id=$1", extra.ID)
	assert(1)
}
