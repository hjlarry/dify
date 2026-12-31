package transport_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const catHeader = "X-Dify-Catalog"

type openFixture struct {
	*consoleFixture
	handler             http.Handler
	jar                 cookies
	owner, tenant, hash string
}

func openTest(t *testing.T) *openFixture {
	f := fixture(t)
	jar := f.setup()
	ids := payload(f.expect("GET", "/identity", "", jar, 200))
	o := transport.NewOpenAPI(transport.Console{Auth: f.auth})
	o.Register(f.mux)
	handler := o.Stamp(httpserver.BrowserAccess(f.mux, f.auth.Config.Console, nil))
	a := &openFixture{consoleFixture: f, jar: jar, handler: handler, owner: ids["account"].(string), tenant: ids["tenant"].(string)}
	r := a.request("GET", "/_catalog", "", "", 200, "old")
	a.hash = fmt.Sprintf("%x", sha256.Sum256(r.Body.Bytes()))
	if a.hash != r.Header().Get(catHeader) || !bytes.HasSuffix(r.Body.Bytes(), []byte("}}")) {
		t.Fatal("catalog fingerprint differs from response")
	}
	return a
}

func (f *openFixture) request(method, path, key, body string, status int, catalog ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, "/openapi/v1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for name, value := range f.jar {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	if key != "" {
		r.Header.Set("Authorization", "bEaReR  "+key+" ")
	}
	for _, v := range catalog {
		r.Header.Add(catHeader, v)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != status || f.hash != "" && w.Header().Get(catHeader) != f.hash {
		f.t.Fatalf("%s %s want %d, got %d %s", method, path, status, w.Code, w.Body)
	}
	return w
}

func (f *openFixture) pat(workspaces, resources string) string {
	f.t.Helper()
	body := fmt.Sprintf(`{"name":"Test","expiration":"never","resource_scope":{"mode":%q},"workspace_scope":{"mode":%q}}`, resources, workspaces)
	return payload(f.expect("POST", personalPath+"s", body, f.jar, 201))["secret"].(string)
}

func TestOpenCatalog(t *testing.T) {
	f := openTest(t)
	catalog := payload(f.request("GET", "/_catalog", "", "", 200))["ops"].(map[string]any)
	for name, path := range map[string]string{"get.workspace": "workspaces", "describe.workspace": "workspaces/{workspace_id}", "describe.account": "account"} {
		entry := catalog[name].(map[string]any)
		if entry["method"] != "GET" || entry["path"] != "/openapi/v1/"+path || entry["effect"] != "read" || entry["input"] == nil {
			t.Fatal(name, entry)
		}
	}
	if got := f.request("GET", "/_version", "", "", 200, "old").Body.String(); got != `{"version":"1.21.1","edition":"COMMUNITY"}`+"\n" {
		t.Fatal(got)
	}
	if payload(f.request("GET", "/_health", "", "", 200))["ok"] != true {
		t.Fatal("health")
	}
	for key, message := range map[string]string{"": "bearer required", "no": "invalid bearer", "dpat_bad": "invalid bearer", "sk-bad": "invalid_bearer"} {
		w := f.request("GET", "/account", key, "", 401, "old")
		if w.Header().Get("WWW-Authenticate") != `Bearer realm="api"` || w.Header().Get("Cache-Control") != "no-store" || w.Body.String() != fmt.Sprintf(`{"code":"unauthorized","message":%q,"status":401}`, message) {
			t.Fatal(w.Header(), w.Body)
		}
	}
	key := f.pat("all", "all")
	for _, old := range []string{"", "old"} {
		data := payload(f.request("GET", "/account", key, "", 412, old))
		if data["code"] != "catalog_stale" || data["hint"] == nil {
			t.Fatal(data)
		}
	}
	f.request("GET", "/account", key, "", 200, f.hash)
	f.auth.Config.DisableBearer = true
	if data := payload(f.request("GET", "/account", "", "", 503)); data["code"] != "unknown" || data["message"] != "Internal Server Error" {
		t.Fatal(data)
	}
	f.request("GET", "/_version", "", "", 200)
	f.auth.Config.DisableOpenAPI = true
	mux := httpserver.NewMux()
	api := transport.NewOpenAPI(transport.Console{Auth: f.auth})
	api.Register(mux)
	cfg := f.auth.Config.Console
	cfg.OpenAPIOrigins = "https://tools.example.org"
	disabled := api.Stamp(httpserver.BrowserAccess(mux, cfg, nil))
	for _, method := range []string{"OPTIONS", "GET"} {
		req := httptest.NewRequest(method, "/openapi/v1/_health", nil)
		req.Header.Set("Origin", cfg.OpenAPIOrigins)
		req.Header.Set("Access-Control-Request-Method", "GET")
		w := httptest.NewRecorder()
		disabled.ServeHTTP(w, req)
		if w.Code != 404 || w.Header().Get(catHeader) != "" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(w.Code, w.Header())
		}
	}
}

func TestOpenBearerLimits(t *testing.T) {
	f := openTest(t)
	f.auth.Config.OpenAPIPerMinute = 1
	key := f.pat("all", "all")
	f.request("GET", "/account", key, "", 200)
	limited := f.request("GET", "/workspaces", key, "", 429)
	delay, err := strconv.Atoi(limited.Header().Get("Retry-After"))
	if err != nil || delay < 1 || delay > 60 || payload(limited)["code"] != "too_many_requests" {
		t.Fatal(limited.Header(), limited.Body)
	}
	f.request("GET", "/account", "dpat_bad", "", 401)
	f.request("GET", "/account", "dpat_bad", "", 429)
	for range 2 {
		f.request("GET", "/account", "other", "", 401)
	}
	var tokenBucket bool
	for _, k := range f.redis.Keys() {
		if strings.Contains(k, key) {
			t.Fatal("secret in Redis key")
		}
		if k == fmt.Sprintf("isolated:rl:token_id:token:%x", sha256.Sum256([]byte(key))) {
			tokenBucket = true
		}
	}
	if !tokenBucket {
		t.Fatal("missing token bucket")
	}
	f.auth.Config.OpenAPIPerMinute = 0
	f.request("GET", "/account", key, "", 200)
}

func TestOpenPersonalWorkspace(t *testing.T) {
	f := openTest(t)
	key := f.pat("none", "all")
	account := payload(f.request("GET", "/account", key, "", 200))
	if len(account["workspaces"].([]any)) != 0 || account["default_workspace_id"] != nil || account["account"].(map[string]any)["id"] != f.owner {
		t.Fatal(account)
	}
	if data := payload(f.request("GET", "/workspaces", key, "", 200)); data["total"] != float64(1) {
		t.Fatal(data)
	}
	if data := payload(f.request("GET", "/workspaces/"+f.tenant, key, "", 403)); data["message"] != "Workspace is outside the PAT scope." {
		t.Fatal(data)
	}
	f.request("GET", "/workspaces/bad", key, "", 404)
	archived := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name,status,created_at) VALUES($1,'Former','archive','2019-01-02')", archived)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(id,tenant_id,account_id,role,current) VALUES(gen_random_uuid(),$1,$2,'normal',false)", archived, f.owner)
	all := f.pat("all", "none")
	account = payload(f.request("GET", "/account", all, "", 200))
	if len(account["workspaces"].([]any)) != 2 || account["default_workspace_id"] != f.tenant || account["subject_email"] != account["account"].(map[string]any)["email"] {
		t.Fatal(account)
	}
	f.request("GET", "/workspaces/"+archived, all, "", 404)
	detail := payload(f.request("GET", "/workspaces/"+f.tenant, all, "", 200))
	if detail["role"] != "owner" || len(detail["created_at"].(string)) != 19 {
		t.Fatal(detail)
	}
	first := payload(f.request("GET", "/workspaces?limit=1&limit=2", all, "", 200))
	hint := first["hints"].([]any)[0].(map[string]any)
	if first["data"].([]any)[0].(map[string]any)["id"] != archived || hint["op"] != "get.workspace" || hint["input"].(map[string]any)["page"] != float64(2) {
		t.Fatal(first)
	}
	for _, page := range []string{"2.0", "9223372036854775807"} {
		data := payload(f.request("GET", "/workspaces?limit=2&page="+page, all, "", 200))
		if len(data["data"].([]any)) != 0 || data["has_more"] != false {
			t.Fatal(data)
		}
	}
	invalid := payload(f.request("GET", "/workspaces?limit=101&page=b&x=1", all, "", 422))
	if invalid["code"] != "invalid_param" || len(invalid["details"].([]any)) != 3 {
		t.Fatal(invalid)
	}
	pgtest.Exec(t, f.db, "DELETE FROM tenant_account_joins WHERE tenant_id=$1", f.tenant)
	f.request("GET", "/workspaces/"+f.tenant, all, "", 403)
	pgtest.Exec(t, f.db, "UPDATE personal_access_tokens SET revoked_at=now() WHERE account_id=$1", f.owner)
	f.request("GET", "/account", all, "", 401)
}

func TestOpenResourceWorkspace(t *testing.T) {
	f := openTest(t)
	pgtest.Exec(t, f.db, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'A','chat',false,true)", appA, f.tenant)
	body := fmt.Sprintf(`{"name":"Live","resources":[{"type":"app","id":%q}]}`, appA)
	key := payload(f.expect("POST", "/console/api/resource-access-tokens", body, f.jar, 201))["token"].(string)
	f.request("GET", "/account", key, "", 403)
	f.request("GET", "/workspaces/"+f.tenant, key, "", 403)
	f.request("GET", "/workspaces", key, "", 412, "old")
	f.request("GET", "/workspaces?workspace_id="+other, key, "", 403)
	data := payload(f.request("GET", "/workspaces", key, "", 200))
	row := data["data"].([]any)[0].(map[string]any)
	if row["role"] != "" || row["id"] != f.tenant {
		t.Fatal(data)
	}
	pgtest.Exec(t, f.db, "DELETE FROM apps WHERE id=$1", appA)
	f.request("GET", "/workspaces", key, "", 403)
}
