package repo

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func testSecrets() domain.MCPSecrets {
	return domain.MCPSecrets{AccessDigest: domain.OAuthDigest(uuid.NewString()), RefreshDigest: domain.OAuthDigest(uuid.NewString()), AccessExpiry: time.Now().Add(time.Hour), RefreshExpiry: time.Now().Add(30 * 24 * time.Hour)}
}

func mcpGrantFixture(t *testing.T) (*Store, domain.MCPConnect) {
	t.Helper()
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	account, tenant := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `insert into accounts(id,email,name,status) values($1,'member@example.org','Member','active')`, account)
	pgtest.Exec(t, db, `insert into tenants(id,name) values($1,$2)`, tenant, strings.Repeat("工作区", 35))
	pgtest.Exec(t, db, `insert into tenant_account_joins(tenant_id,account_id,role) values($1,$2,'owner')`, tenant, account)
	c := domain.MCPClient{ID: uuid.NewString(), ClientID: "dfokc_test", Kind: "dcr", Name: strings.Repeat("测试", 60), Redirects: []string{"http://localhost/cb"}, IssuedAt: time.Now()}
	if err := s.RegisterMCPClient(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	r := domain.MCPResource{Path: domain.OpenAPIResource, Scopes: []string{"openapi:read", "openapi:write"}}
	code := domain.MCPAuthorizationCode{AccountID: account, TenantID: &tenant, ClientID: c.ClientID, ClientName: c.Name, ClientRef: c.ID, ResourcePath: r.Path, Scopes: []string{"openapi:read"}}
	return s, domain.MCPConnect{GrantID: uuid.NewString(), Resource: r, Code: code, Secrets: testSecrets()}
}

func TestMCPReplaceGrant(t *testing.T) {
	s, in := mcpGrantFixture(t)
	ctx := t.Context()
	if update, err := s.ConnectMCP(ctx, in); err != nil || len(update.Invalidated) != 0 || update.Scope != "openapi:read" {
		t.Fatal(update.Scope, err)
	}
	var good bool
	if err := s.pool.QueryRow(ctx, `select length(device_label)=191 and right(device_label,36)=grant_id::text and prefix='dfoa_' and subject_issuer='dify:account' and client_id='dify-mcp' from oauth_access_tokens where grant_id=$1`, in.GrantID).Scan(&good); err != nil || !good {
		t.Fatal(good, err)
	}
	all := in
	all.GrantID, all.Code.TenantID, all.Secrets = uuid.NewString(), nil, testSecrets()
	if update, err := s.ConnectMCP(ctx, all); err != nil || len(update.Invalidated) != 0 {
		t.Fatal(err)
	}
	replacement := in
	replacement.GrantID = uuid.NewString()
	replacement.Secrets.AccessDigest = domain.OAuthDigest("new")
	if _, err := s.ConnectMCP(ctx, replacement); err == nil {
		t.Fatal("duplicate refresh committed")
	}
	check := func(want ...string) {
		t.Helper()
		grants, err := s.MCPConnections(ctx, in.Code.AccountID, in.Resource.Paths())
		if err != nil || len(grants) != len(want) {
			t.Fatal(len(grants), err)
		}
		for _, g := range grants {
			if !slices.Contains(want, g.ID) {
				t.Fatal(g.ID)
			}
		}
	}
	check(all.GrantID, in.GrantID)
	replacement.Secrets = testSecrets()
	if update, err := s.ConnectMCP(ctx, replacement); err != nil || !slices.Equal(update.Invalidated, []string{in.Secrets.AccessDigest}) {
		t.Fatal(err)
	}
	check(all.GrantID, replacement.GrantID)
	if _, _, err := s.MCPRefreshGrant(ctx, in.Secrets.RefreshDigest); !errors.Is(err, domain.ErrMCPRefresh) {
		t.Fatal(err)
	}
	if rev, err := s.RevokeMCP(ctx, "", all.Secrets.RefreshDigest); err != nil || rev.GrantID != all.GrantID ||
		rev.Resource != all.Resource.Path || !slices.Equal(rev.Invalidated, []string{all.Secrets.AccessDigest}) {
		t.Fatal(err)
	}
	if _, err := s.RevokeMCP(ctx, "", replacement.Secrets.AccessDigest); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestMCPRefreshRotation(t *testing.T) {
	s, in := mcpGrantFixture(t)
	ctx := t.Context()
	if _, err := s.ConnectMCP(ctx, in); err != nil {
		t.Fatal(err)
	}
	a := in.Code.AccountID
	tenant := *in.Code.TenantID
	rotation := domain.MCPRotation{GrantID: in.GrantID, Resource: in.Resource, RefreshDigest: in.Secrets.RefreshDigest, ClientID: in.Code.ClientID, Secrets: testSecrets()}
	expect := func(want error) {
		t.Helper()
		if _, err := s.RotateMCP(ctx, rotation); !errors.Is(err, want) {
			t.Fatal(err, want)
		}
	}
	expect(domain.ErrMCPTarget)
	rotation.CorrectResource = true
	rotation.ClientID = "other"
	expect(domain.ErrMCPRefreshOwner)
	rotation.ClientID = in.Code.ClientID
	pgtest.Exec(t, s.pool, `delete from tenant_account_joins where account_id=$1`, a)
	expect(domain.ErrMCPRefreshInactive)
	pgtest.Exec(t, s.pool, `insert into tenant_account_joins(tenant_id,account_id,role) values($1,$2,'editor')`, tenant, a)
	pgtest.Exec(t, s.pool, `update accounts set status='banned' where id=$1`, a)
	expect(domain.ErrMCPRefreshInactive)
	pgtest.Exec(t, s.pool, `update accounts set status='active' where id=$1`, a)
	pgtest.Exec(t, s.pool, `update oauth_refresh_tokens set expires_at=now() where grant_id=$1`, in.GrantID)
	expect(domain.ErrMCPRefreshInactive)
	pgtest.Exec(t, s.pool, `update oauth_refresh_tokens set expires_at=now()+interval '1 hour' where grant_id=$1`, in.GrantID)
	// A new secret failing to persist must not consume the original refresh token.
	rotation.Secrets.RefreshDigest = in.Secrets.RefreshDigest
	if _, err := s.RotateMCP(ctx, rotation); err == nil {
		t.Fatal("accepted duplicate digest")
	}
	rotation.Secrets = testSecrets()
	result, err := s.RotateMCP(ctx, rotation)
	if err != nil || result.Scope != "openapi:read" || !slices.Equal(result.Invalidated, []string{in.Secrets.AccessDigest}) {
		t.Fatal("rotation", err)
	}
	cred := domain.OAuthCredential{Digest: rotation.Secrets.AccessDigest, Resource: in.Resource.Path, AllowGrants: true}
	if b, err := s.OAuthBearer(ctx, cred); err != nil || b.Grant != in.GrantID {
		t.Fatal("new bearer", err)
	}
	rotation.ClientID = "other"
	expect(domain.ErrMCPRefreshOwner)
	rotation.ClientID = in.Code.ClientID
	if update, err := s.RotateMCP(ctx, rotation); !errors.Is(err, domain.ErrMCPRefreshReused) || !slices.Equal(update.Invalidated, []string{rotation.Secrets.AccessDigest}) {
		t.Fatal("reuse", err)
	}
	if _, err := s.OAuthBearer(ctx, cred); !errors.Is(err, domain.ErrBearerInvalid) {
		t.Fatal("revoked bearer still valid", err)
	}
	expect(domain.ErrMCPRefresh)
}

func TestMCPGrantKnowledgeLimits(t *testing.T) {
	s, in := mcpGrantFixture(t)
	ctx := t.Context()
	in.Resource = domain.MCPResource{Path: domain.KnowledgeResource, Scopes: []string{"knowledge:read"}}
	in.Code.ResourcePath = in.Resource.Path
	in.Code.Scopes = in.Resource.Scopes
	if _, err := s.ConnectMCP(ctx, in); !errors.Is(err, domain.ErrMCPInvalidCode) {
		t.Fatal("missing limits", err)
	}
	first, second := uuid.NewString(), uuid.NewString()
	in.Code.Limits = []string{first, first}
	if _, err := s.ConnectMCP(ctx, in); err == nil {
		t.Fatal("incomplete grant committed")
	}
	in.Code.Limits = []string{first, second}
	if _, err := s.ConnectMCP(ctx, in); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.pool.QueryRow(ctx, `select count(*) from knowledge_agent_grant_spaces s join oauth_access_tokens b on b.grant_id=s.grant_id where s.tenant_id=$1 and s.control_space_id in ($2,$3) and b.client_id='knowledge-agent'`, *in.Code.TenantID, first, second).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestMCPConcurrentRotation(t *testing.T) {
	s, in := mcpGrantFixture(t)
	ctx := t.Context()
	if _, err := s.ConnectMCP(ctx, in); err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 8)
	for range 8 {
		go func() {
			_, err := s.RotateMCP(ctx, domain.MCPRotation{GrantID: in.GrantID, Resource: in.Resource, RefreshDigest: in.Secrets.RefreshDigest, ClientID: in.Code.ClientID, CorrectResource: true, Secrets: testSecrets()})
			ch <- err
		}()
	}
	success, replay := 0, 0
	for range 8 {
		switch err := <-ch; err {
		case nil:
			success++
		case domain.ErrMCPRefreshReused:
			replay++
		case domain.ErrMCPRefresh:
		default:
			t.Error(err)
		}
	}
	if success != 1 || replay != 1 {
		t.Fatal(success, replay)
	}
	var live int
	if err := s.pool.QueryRow(ctx, `select (select count(*) from oauth_grants where revoked_at is null)+(select count(*) from oauth_refresh_tokens)+(select count(*) from oauth_access_tokens where token_hash is not null)`).Scan(&live); err != nil || live != 0 {
		t.Fatal(live, err)
	}
}
