package repo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestExistingOAuthBearer(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := New(db, t.TempDir())
	account, tenant, grant, token := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	cred := domain.OAuthCredential{Digest: strings.Repeat("a", 64), Resource: domain.OpenAPIResource, AllowGrants: true}
	pgtest.Exec(t, db, "INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.test','active')", account)
	pgtest.Exec(t, db, `INSERT INTO oauth_access_tokens(id,subject_email,account_id,client_id,device_label,prefix,token_hash,expires_at)
 VALUES($1,'owner@example.test',$2,'difyctl','Local','dfok_',$3,now()+interval '1 day')`, token, account, cred.Digest)
	check := func(k domain.OAuthCredential, ok bool) domain.OAuthBearer {
		t.Helper()
		b, err := s.OAuthBearer(ctx, k)
		if ok {
			if err != nil || b.Token != token || !b.CreatedAt.Before(b.ExpiresAt) || b.Client != "difyctl" || b.Email != "owner@example.test" {
				t.Fatal(b, err)
			}
		} else if !errors.Is(err, domain.ErrBearerInvalid) || b.Token != "" {
			t.Fatal("expected invalid", b, err)
		}
		return b
	}
	other := cred
	other.Resource = "/another/mcp"
	check(other, false)
	external := cred
	external.External = true
	check(external, false)
	if b := check(cred, true); b.Account != account || !b.Allows(true) || b.Status != "active" {
		t.Fatal(b)
	}
	pgtest.Exec(t, db, "UPDATE oauth_access_tokens SET prefix='dfoe_' WHERE id=$1", token)
	check(cred, false)
	check(external, false)
	pgtest.Exec(t, db, "UPDATE oauth_access_tokens SET account_id=NULL WHERE id=$1", token)
	check(external, true)
	pgtest.Exec(t, db, `INSERT INTO oauth_grants(id,tenant_id,account_id,resource,kind,name,scope)
 VALUES($1,$2,$3,$4,'oauth','Scoped','openapi:read')`, grant, tenant, account, cred.Resource)
	pgtest.Exec(t, db, "UPDATE oauth_access_tokens SET prefix='dfoa_',account_id=$2,grant_id=$3,last_used_at=NULL WHERE id=$1", token, account, grant)
	check(other, false)
	disabled := cred
	disabled.AllowGrants = false
	check(disabled, false)
	used := func(want bool) {
		t.Helper()
		var b, g bool
		if err := db.QueryRow(ctx, "SELECT k.last_used_at IS NOT NULL,g.last_used_at IS NOT NULL FROM oauth_access_tokens k JOIN oauth_grants g ON g.id=k.grant_id WHERE k.id=$1", token).Scan(&b, &g); err != nil || b != want || g != want {
			t.Fatal(b, g, err)
		}
	}
	used(false)
	if b := check(cred, true); b.Grant != grant || b.Tenant != tenant || !b.Allows(false) || b.Allows(true) {
		t.Fatal(b)
	}
	used(true)
	pgtest.Exec(t, db, "UPDATE oauth_grants SET scope='openapi:write' WHERE id=$1", grant)
	if b := check(cred, true); !b.Allows(false) || !b.Allows(true) {
		t.Fatal(b)
	}
	pgtest.Exec(t, db, "UPDATE oauth_grants SET expires_at=now() WHERE id=$1", grant)
	check(cred, false)
	pgtest.Exec(t, db, "UPDATE oauth_grants SET expires_at=NULL,revoked_at=now() WHERE id=$1", grant)
	check(cred, false)
	pgtest.Exec(t, db, "UPDATE oauth_grants SET revoked_at=NULL WHERE id=$1", grant)
	old := cred.Digest
	cred.Digest = strings.Repeat("b", 64)
	pgtest.Exec(t, db, "UPDATE oauth_access_tokens SET expires_at=now()-interval '1 day',token_hash=$2 WHERE id=$1", token, cred.Digest)
	if err := sqlc.New(db).ExpireOAuthBearer(ctx, sqlc.ExpireOAuthBearerParams{Token: token, Digest: &old}); err != nil {
		t.Fatal(err)
	}
	var live bool
	if err := db.QueryRow(ctx, "SELECT token_hash=$2 AND revoked_at IS NULL FROM oauth_access_tokens WHERE id=$1", token, cred.Digest).Scan(&live); err != nil || !live {
		t.Fatal("stale credential retired the new bearer", err)
	}
	check(cred, false)
	if err := db.QueryRow(ctx, "SELECT token_hash IS NULL AND revoked_at IS NOT NULL FROM oauth_access_tokens WHERE id=$1", token).Scan(&live); err != nil || !live {
		t.Fatal("expired hash retained", err)
	}
}

// spec: knowledge-agent-access/last-use-is-updated-sparingly
func TestOAuthBearerUseWindow(t *testing.T) {
	for _, competing := range []string{"use", "rotation", "revocation"} {
		t.Run(competing, func(t *testing.T) {
			s, in := mcpGrantFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if _, err := s.ConnectMCP(ctx, in); err != nil {
				t.Fatal(err)
			}
			cred := domain.OAuthCredential{Digest: in.Secrets.AccessDigest, Resource: in.Resource.Path, AllowGrants: true}
			// Let a second request read the old timestamps and credentials before
			// committing the first transaction. Both rows are locked in order.
			tx, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			var first time.Time
			if err := tx.QueryRow(ctx, `UPDATE oauth_grants SET last_used_at=now() WHERE id=$1 RETURNING last_used_at`, in.GrantID).Scan(&first); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `UPDATE oauth_access_tokens SET last_used_at=now() WHERE grant_id=$1`, in.GrantID); err != nil {
				t.Fatal(err)
			}
			switch competing {
			case "rotation":
				_, err = tx.Exec(ctx, `UPDATE oauth_access_tokens SET token_hash=$2 WHERE grant_id=$1`, in.GrantID, testSecrets().AccessDigest)
			case "revocation":
				_, err = tx.Exec(ctx, `UPDATE oauth_grants SET revoked_at=now() WHERE id=$1`, in.GrantID)
			}
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := s.OAuthBearer(ctx, cred); done <- err }()
			for {
				var waiting bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("use did not wait for first commit: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if competing != "use" {
				if !errors.Is(err, domain.ErrBearerInvalid) {
					t.Fatal("stale credential still valid", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(advanced bool) {
				t.Helper()
				if _, err := s.OAuthBearer(ctx, cred); err != nil {
					t.Fatal(err)
				}
				var token, grant time.Time
				if err := s.pool.QueryRow(ctx, `SELECT a.last_used_at,g.last_used_at FROM oauth_access_tokens a JOIN oauth_grants g ON g.id=a.grant_id WHERE g.id=$1`, in.GrantID).Scan(&token, &grant); err != nil {
					t.Fatal(err)
				}
				if !token.Equal(grant) || advanced && !token.After(first) || !advanced && !token.Equal(first) {
					t.Fatalf("unexpected usage window first=%v token=%v grant=%v advanced=%v", first, token, grant, advanced)
				}
			}
			check(false)
			pgtest.Exec(t, s.pool, `UPDATE oauth_grants SET last_used_at=now()-interval '301 seconds' WHERE id=$1`, in.GrantID)
			pgtest.Exec(t, s.pool, `UPDATE oauth_access_tokens SET last_used_at=now()-interval '301 seconds' WHERE grant_id=$1`, in.GrantID)
			check(true)
		})
	}
}
