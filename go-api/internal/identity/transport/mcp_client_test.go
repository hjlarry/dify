package transport_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const registrationPath = "/openapi/v1/oauth/register"
const oldRegistrationPath = "/mcp/knowledge/oauth/register"
const clientRequest = `{"client_name":"  Local\u001F Agent\n ","redirect_uris":["http://localhost:8777/finish","https://client.example/cb?x=1"]}`

func mcpRegistrationFixture(t *testing.T) *consoleFixture {
	t.Helper()
	f := fixture(t)
	f.auth.Config.MCPRegistrationPerIP = 20
	f.auth.Config.MCPRegistrationGlobal = 400
	return f
}

// spec: knowledge-agent-access/plain-http-redirect-to-a-remote-host
// spec: knowledge-agent-access/number-of-redirect-addresses
// spec: knowledge-agent-access/registration-turned-off
// spec: knowledge-agent-access/feature-disabled
func TestMCPRegistration(t *testing.T) {
	f := mcpRegistrationFixture(t)
	cfg := &f.auth.Config
	cfg.DisableOpenAPI = true
	for _, path := range []string{registrationPath, oldRegistrationPath} {
		w := f.expect("POST", path, clientRequest, nil, 404)
		if p := payload(w); p["error"] != "agent_access_unavailable" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(p)
		}
	}
	cfg.KnowledgeFS = true
	cfg.DisableOAuthRegistration = true
	f.expect("POST", registrationPath, clientRequest, nil, 403)
	f.expect("POST", registrationPath, "null", nil, 400)
	cfg.DisableOAuthRegistration = false
	req := httptest.NewRequest("POST", registrationPath, strings.NewReader(strings.Repeat("x", domain.ClientMetadataLimit+1)))
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = -1
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != 413 || payload(w)["error"] != "payload_too_large" {
		t.Fatal(w.Code, w.Body)
	}
	for _, raw := range []string{"[", "null", "[]", `{"redirect_uris":["https://client.example"],"grant_types":["refresh_token"]}`} {
		if p := payload(f.expect("POST", registrationPath, raw, nil, 400)); p["error"] != "invalid_client_metadata" {
			t.Error(p)
		}
	}
	for _, uris := range []string{`null`, `[]`, `[null]`, `["https://ok.example","http://host.example"]`, `["https://bad@example.org"]`, `["http://127.0.0.2/"]`, `["http://localhost/ok#fragment"]`, `["https://host:70000/x"]`} {
		if p := payload(f.expect("POST", registrationPath, `{"redirect_uris":`+uris+"}", nil, 400)); p["error"] != "invalid_redirect_uri" {
			t.Error(uris, p)
		}
	}
	seen := map[string]bool{}
	for _, path := range []string{registrationPath, oldRegistrationPath} {
		w := f.expect("POST", path, clientRequest, nil, 201)
		p := payload(w)
		id := p["client_id"].(string)
		if len(id) != 30 || !strings.HasPrefix(id, "dfokc_") || seen[id] || p["client_name"] != "Local Agent" || p["client_secret"] != nil || len(p) != 7 || p["token_endpoint_auth_method"] != "none" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(p)
		}
		seen[id] = true
		var valid bool
		if err := f.db.QueryRow(t.Context(), `select kind='dcr' and client_id_hash=$2 and name='Local Agent'
       and redirect_uris='["http://localhost:8777/finish","https://client.example/cb?x=1"]'::jsonb and floor(extract(epoch from created_at))=$3::bigint
       from oauth_clients where client_id=$1`, id, fmt.Sprintf("%x", sha256.Sum256([]byte(id))), int64(p["client_id_issued_at"].(float64))).Scan(&valid); err != nil || !valid {
			t.Fatal(valid, err)
		}
	}
}

// spec: knowledge-agent-access/per-address-limit
// spec: knowledge-agent-access/deployment-ceiling
func TestMCPRegistrationLimits(t *testing.T) {
	f := mcpRegistrationFixture(t)
	cfg := &f.auth.Config
	cfg.MCPRegistrationPerIP = 2
	cfg.MCPRegistrationGlobal = 2
	const global = "isolated:authorization_server:dcr-global"
	const key = "isolated:authorization_server:dcr:192.0.2.1"
	if err := f.redis.Set(key, "0"); err != nil {
		t.Error(err)
	}
	first := f.expect("POST", registrationPath, `{}`, nil, 400)
	if payload(first)["error"] != "invalid_redirect_uri" || f.redis.TTL(key) != time.Hour {
		t.Fatal("missing counter repair")
	}
	f.redis.FastForward(120 * time.Second)
	f.expect("POST", oldRegistrationPath, clientRequest, nil, 201)
	w := f.expect("POST", registrationPath, clientRequest, nil, 429)
	if payload(w)["error"] != "slow_down" || w.Header().Get("Retry-After") != "3480" {
		t.Fatal(w.Header(), w.Body)
	}
	if n, _ := f.redis.Get(global); n != "2" {
		t.Fatal(n)
	}
	cfg.TrustedProxyCIDRs = "192.0.2.0/24"
	r := httptest.NewRequest("POST", registrationPath, strings.NewReader(clientRequest))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", "198.51.100.88")
	w = httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 429 || payload(w)["error"] != "temporarily_unavailable" || w.Header().Get("Retry-After") != "3480" {
		t.Fatal(w.Code, w.Body, w.Header())
	}
	f.redis.FastForward(time.Hour)
	cfg.MCPRegistrationPerIP = 3
	cfg.MCPRegistrationGlobal = 10
	done := make(chan int, 12)
	for range 12 {
		go func() { done <- f.send("POST", registrationPath, clientRequest, nil, false).Code }()
	}
	counts := map[int]int{}
	for range 12 {
		counts[<-done]++
	}
	if counts[201] != 3 || counts[429] != 9 {
		t.Fatal(counts)
	}
}

func TestMCPRegistrationPrunesIdle(t *testing.T) {
	f := mcpRegistrationFixture(t)
	jar := f.setup()
	owner := payload(f.expect("GET", "/identity", "", jar, 200))["account"].(string)
	for _, name := range []string{"expired", "active", "recent", "metadata", "unused"} {
		id := uuid.NewString()
		pgtest.Exec(t, f.db, `insert into oauth_clients(id,client_id,client_id_hash,kind,name,redirect_uris,created_at,last_used_at)
      values($1,$2::text,$2::text,case when $2::text='metadata' then 'cimd' else 'dcr' end,$2::text,'[]',now()-interval '40 days',case when $2='recent' then now() end)`, id, name)
		if name == "expired" || name == "active" {
			pgtest.Exec(t, f.db, `insert into oauth_grants(id,account_id,kind,resource,name,scope,client_ref,expires_at)
         values(gen_random_uuid(),$1,'oauth',$2,$3::text,'openapi:read',$4,case when $3::text='expired' then now() end)`, owner, domain.OpenAPIResource, name, id)
		}
	}
	f.expect("POST", registrationPath, clientRequest, nil, 201)
	var kept string
	if err := f.db.QueryRow(t.Context(), `select string_agg(name,',' order by name) from oauth_clients where name<>'Local Agent'`).Scan(&kept); err != nil || kept != "active,metadata,recent" {
		t.Fatal(kept, err)
	}
}

// spec: knowledge-agent-access/loopback-port-differs
// spec: knowledge-agent-access/number-of-redirect-addresses
// spec: knowledge-agent-access/registration-turned-off
// spec: knowledge-agent-access/client-from-a-host-that-is-not-allowed
// spec: knowledge-agent-access/metadata-document-changes-after-a-client-signed-in
func TestMCPClientMetadata(t *testing.T) {
	f := mcpRegistrationFixture(t)
	ctx := t.Context()
	dynamic := payload(f.expect("POST", registrationPath, clientRequest, nil, 201))["client_id"].(string)
	a := f.auth
	d, err := a.ResolveMCPClient(ctx, dynamic)
	if err != nil || !d.AllowsRedirect("http://localhost:9999/finish") || !d.AllowsRedirect("https://client.example/cb?x=1") {
		t.Fatal(d, err)
	}
	for _, bad := range []string{"http://127.0.0.1:9999/finish", "http://localhost:9999/other", "http://localhost:9999/finish?q=1", "http://localhost:9999/finish#x", "https://client.example:443/cb?x=1", "https://client.example/cb"} {
		if d.AllowsRedirect(bad) {
			t.Fatal("allowed", bad)
		}
	}
	a.Config.DisableOAuthRegistration = true
	assertInvalid := func(id, sub string) {
		t.Helper()
		var r *domain.Rejection
		if _, err := a.ResolveMCPClient(ctx, id); !errors.As(err, &r) || r.Code != "invalid_client" || !strings.Contains(r.Message, sub) {
			t.Fatal(id, err, sub)
		}
	}
	assertInvalid(dynamic, "Unknown")
	assertInvalid("", "required")
	const id = "https://client.example/metadata"
	const document = `{"client_id":"https://client.example/metadata","redirect_uris":["http://[::1]:3000/path?x=y","https://client.example/callback"]}`
	var calls atomic.Int32
	response := document
	var failure error
	a.FetchClientMetadata = func(_ context.Context, requested string) ([]byte, error) {
		if requested != id {
			t.Error("unexpected fetch", requested)
		}
		calls.Add(1)
		return []byte(response), failure
	}
	a.Config.MCPClientMetadataHosts = " , CLIENT.example, other.example  "
	assertInvalid("https://other.client.example/x", "not allowed")
	assertInvalid("https://user@client.example/x", "Unknown")
	assertInvalid("https://client.example/", "Unknown")
	if calls.Load() != 0 {
		t.Fatal("unapproved request")
	}
	failure = errors.New("offline")
	assertInvalid(id, "could not be fetched")
	failure = nil
	first, err := a.ResolveMCPClient(ctx, id)
	if err != nil || first.Name != "client.example" || first.Kind != "cimd" || first.ID == "" || !first.AllowsRedirect("http://[::1]:9123/path?x=y") || first.AllowsRedirect("http://[::1]:9123/path?x=z") {
		t.Fatal(first, err)
	}
	a.Config.MCPClientMetadataHosts = "other.example"
	assertInvalid(id, "not allowed")
	a.Config.MCPClientMetadataHosts = ""
	if _, err = a.ResolveMCPClient(ctx, id); err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	pgtest.Exec(t, f.db, `update oauth_clients set metadata_fetched_at=now()-interval '25 hours' where id=$1`, first.ID)
	failure = errors.New("unavailable")
	if cached, err := a.ResolveMCPClient(ctx, id); err != nil || cached.ID != first.ID || calls.Load() != 3 {
		t.Fatal(cached, err)
	}
	failure = nil
	for data, why := range map[string]string{
		strings.Repeat(" ", 5121): "larger than",
		"{":                       "not valid JSON",
		"[]":                      "different client",
		`{"client_id":"https://another.example/x"}`:                                              "different client",
		`{"client_id":"https://client.example/metadata","redirect_uris":["http://example.org"]}`: "invalid redirect",
	} {
		response = data
		assertInvalid(id, why)
	}
	response = `{"client_id":"https://client.example/metadata","client_name":"Updated","redirect_uris":["https://example.com/new"]}`
	done := make(chan error, 8)
	for range 8 {
		go func() {
			next, err := a.ResolveMCPClient(ctx, id)
			if err == nil && (next.ID != first.ID || next.Name != "Updated" || !next.AllowsRedirect("https://example.com/new") || next.AllowsRedirect("https://client.example/callback")) {
				err = errors.New("metadata refresh replaced client or retained removed callback")
			}
			done <- err
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// spec: knowledge-agent-access/loopback-port-differs
// spec: knowledge-agent-access/number-of-redirect-addresses
func TestMCPRedirectBudget(t *testing.T) {
	f := knowledgeBrowser(t)
	uris := []string{"http://127.0.0.1:3000/callback"}
	for i := range 150 {
		uris = append(uris, fmt.Sprintf("https://client.example/%d", i))
	}
	document := func(id string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"client_id": id, "redirect_uris": uris})
		if err != nil || len(body) > 5*1024 {
			t.Fatal(len(body), err)
		}
		return string(body) + strings.Repeat(" ", 5*1024-len(body))
	}
	raw := document("")
	registered := payload(f.expect("POST", registrationPath, raw, nil, 201))
	if len(registered["redirect_uris"].([]any)) != len(uris) {
		t.Fatal("registration truncated redirect list")
	}
	f.expect("POST", registrationPath, raw+" ", nil, 413)
	f.params.Set("client_id", registered["client_id"].(string))
	f.params.Set("redirect_uri", "http://127.0.0.1:51789/callback")
	f.page(200)

	f.auth.FetchClientMetadata = func(_ context.Context, id string) ([]byte, error) {
		switch id {
		case "https://client.example/large":
			return []byte(document(id) + " "), nil
		case "https://client.example/empty":
			return []byte(fmt.Sprintf(`{"client_id":%q,"redirect_uris":[]}`, id)), nil
		}
		return []byte(document(id)), nil
	}
	metadata, err := f.auth.ResolveMCPClient(t.Context(), "https://client.example/exact")
	if err != nil || len(metadata.Redirects) != len(uris) || !metadata.AllowsRedirect(f.params.Get("redirect_uri")) {
		t.Fatal("metadata redirects", err)
	}
	for _, id := range []string{"https://client.example/large", "https://client.example/empty"} {
		var r *domain.Rejection
		if _, err := f.auth.ResolveMCPClient(t.Context(), id); !errors.As(err, &r) || r.Code != "invalid_client" {
			t.Fatal(id, err)
		}
	}
}

// spec: knowledge-agent-access/per-address-limit
// spec: knowledge-agent-access/deployment-ceiling
func TestMCPRegistrationCeilings(t *testing.T) {
	f := mcpRegistrationFixture(t)
	register := func(host int, status int, code string) {
		t.Helper()
		// Refused redirect lists consume the same budget as issued clients.
		r := httptest.NewRequest("POST", registrationPath, strings.NewReader("{}"))
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:12345", host)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if w.Code != status || payload(w)["error"] != code || status == 429 && w.Header().Get("Retry-After") != "3600" {
			t.Fatal(host, w.Code, w.Header(), w.Body)
		}
	}
	for host := 1; host <= 20; host++ {
		for range 20 {
			register(host, 400, "invalid_redirect_uri")
		}
		register(host, 429, "slow_down")
	}
	register(21, 429, "temporarily_unavailable")
	f.redis.FastForward(time.Hour)
	f.expect("POST", registrationPath, clientRequest, nil, 201)
}
