package repo

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestExistingPersonalCredential(t *testing.T) {
	db := pgtest.Open(t)
	auth := usecase.Console{Config: config.Config{SecretKey: "isolated-pat-fixture"}, Accounts: New(db, t.TempDir())}
	const token = "00000000-0000-7000-8000-000000000002"
	const owner = "00000000-0000-7000-8000-000000000003"
	secret := "dpat_00000000000070008000000000000002_" + strings.Repeat("a", 43)
	const digest = "c16ff1a091212bced3ef54ee6cd67ccd82554f47a6fee767ba287e7877dc6d3d"
	tenant, app := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.test','active')", owner)
	pgtest.Exec(t, db, `INSERT INTO personal_access_tokens(id,account_id,name,secret_digest,secret_last_four,resource_scope_mode,workspace_scope_mode,version)
 VALUES ($1,$2,'Legacy',$3,'aaaa','selected','none',2)`, token, owner, digest)
	pgtest.Exec(t, db, `INSERT INTO personal_access_token_resources(id,token_id,resource_id,resource_type,workspace_id,display_name_snapshot,workspace_name_snapshot)
 VALUES(gen_random_uuid(),$1,$2,'app',$3,'App','Old')`, token, app, tenant)
	invalid := func(key string) {
		t.Helper()
		if g, err := auth.PersonalGrant(t.Context(), key); !errors.Is(err, domain.ErrPersonalInvalid) || g.Account != "" {
			t.Fatal(g, err)
		}
		var touched bool
		if err := db.QueryRow(t.Context(), "SELECT last_used_at IS NOT NULL FROM personal_access_tokens WHERE id=$1", token).Scan(&touched); err != nil || touched {
			t.Fatal("invalid attempt modified token", err)
		}
	}
	invalid(secret[:len(secret)-1] + "b")
	pgtest.Exec(t, db, "UPDATE accounts SET status='banned' WHERE id=$1", owner)
	invalid(secret)
	pgtest.Exec(t, db, "UPDATE accounts SET status='active' WHERE id=$1", owner)
	pgtest.Exec(t, db, "UPDATE personal_access_tokens SET expires_at=now() WHERE id=$1", token)
	invalid(secret)
	pgtest.Exec(t, db, "UPDATE personal_access_tokens SET expires_at=NULL WHERE id=$1", token)
	g, err := auth.PersonalGrant(t.Context(), secret)
	if err != nil || g.Account != owner || g.Token != token || g.AllowsWorkspace(tenant) || !g.DiscoversWorkspace(tenant) || !g.AllowsResource("app", app) {
		t.Fatal(g, err)
	}
	var used time.Time
	var version int
	if err = db.QueryRow(t.Context(), "SELECT last_used_at,version FROM personal_access_tokens WHERE id=$1", token).Scan(&used, &version); err != nil || used.IsZero() || version != 2 {
		t.Fatal(used, version, err)
	}
	pgtest.Exec(t, db, "UPDATE personal_access_tokens SET last_used_at=NULL,revoked_at=now() WHERE id=$1", token)
	invalid(secret)
}
