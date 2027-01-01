package transport_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/transport"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial"
	authhttp "github.com/langgenius/dify/go-api/internal/identity"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	storage "github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

type fixture struct {
	t               *testing.T
	base            string
	client          *http.Client
	db              *pgxpool.Pool
	store           *repo.Store
	apps            *usecase.Service
	auth            *accounts.Console
	account, tenant string
}

type emptyInstallation struct{}

func (emptyInstallation) InstalledPlugins(context.Context, string, []string) ([]map[string]any, error) {
	return []map[string]any{}, nil
}
func (emptyInstallation) LatestPlugins(context.Context, []string) ([]map[string]any, error) {
	return []map[string]any{}, nil
}
func (emptyInstallation) MissingPlugins(_ context.Context, _ string, deps []map[string]any) ([]map[string]any, error) {
	return deps, nil
}

func setup(t *testing.T) *fixture {
	t.Helper()
	db := pgtest.Open(t)
	redisDB := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = redisDB.Close() })
	cfg := config.Config{Edition: "COMMUNITY", EncryptDatasetIDs: true, SecretKey: "test-secret", Console: config.Console{
		StoragePath: t.TempDir(), AccessTTL: time.Hour, RefreshTTL: 24 * time.Hour, PasswordLogin: true, LoginLockout: 24 * time.Hour,
		ServiceAPIURL: "https://api.example.test/v1/", AppWebURL: "https://web.example.test"}}
	ports := commercial.NewCommunityPorts()
	mux := httpserver.NewMux()
	console, check := authhttp.Register(mux, cfg, &storage.Connections{PG: db, Redis: redisDB}, ports, ports)
	auth := console.Auth
	store := &repo.Store{Pool: db, Cache: redisDB, StoragePath: cfg.StoragePath, Objects: blob.Local{Root: cfg.StoragePath}}
	service := &usecase.Service{ExportStorage: store.Objects, Apps: store, Auth: auth, Plugins: emptyInstallation{}, Remote: adapter.NewRemote(), Templates: adapter.NewTemplates(cfg.ConsoleWebURL),
		PackageStorage: store.Objects, PackageUploads: files.UploadLimits{File: 2, Audio: 2, Image: 1, Video: 3, Blocked: []string{"exe"}}, PackageLimits: dsl.AgentLimits{Tools: 20, Bytes: 8 << 20, Document: 1 << 20, Entries: 64, Image: 1 << 20, Skill: skill.Limits{Bytes: 2 << 20, Archive: 1 << 20, Readme: 1 << 16, Entries: 30}}}
	transport.API{Service: service, Required: console.Required}.Register(mux)
	mux.HandleFunc("GET /v1/identity", check.Handler(false, nil, func(w http.ResponseWriter, r *http.Request) {
		sub, _ := identity.Service(r.Context())
		httpserver.WriteJSON(w, 200, map[string]string{"id": sub.AppID, "workflow": sub.WorkflowID})
	}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, base: server.URL, client: &http.Client{Jar: jar, Timeout: 15 * time.Second}, db: db, store: store, auth: auth, apps: service}
	f.call("GET", "/apps", "", 401)
	f.call("POST", "/setup", `{"name":"Owner","email":"owner@example.test","password":"Pass123456!","language":"zh-Hans"}`, 201)
	f.call("POST", "/login", fmt.Sprintf(`{"email":"owner@example.test","password":%q}`, base64.StdEncoding.EncodeToString([]byte("Pass123456!"))), 200)
	if err := db.QueryRow(t.Context(), "SELECT tenant_id::text,account_id::text FROM tenant_account_joins WHERE current").Scan(&f.tenant, &f.account); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) send(method, path, body string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(f.t.Context(), method, f.base+"/console/api"+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for _, c := range f.client.Jar.Cookies(req.URL) {
		if c.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", c.Value)
		}
	}
	res, err := f.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, b, err
}

func (f *fixture) call(method, path, body string, want int) map[string]any {
	f.t.Helper()
	status, b, err := f.send(method, path, body)
	if err != nil || status != want {
		f.t.Fatalf("%s %s => %d, want %d, %s %v", method, path, status, want, b, err)
	}
	if want == 204 {
		if len(b) > 0 {
			f.t.Fatal("unexpected response body")
		}
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		f.t.Fatalf("%s: %s: %v", path, b, err)
	}
	return doc
}

func (f *fixture) service(token string, want int) map[string]any {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.t.Context(), "GET", f.base+"/v1/identity", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var doc map[string]any
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil || res.StatusCode != want {
		f.t.Fatalf("Service status %d, want %d, %v %v", res.StatusCode, want, doc, err)
	}
	return doc
}

func TestConsoleApplications(t *testing.T) {
	f := setup(t)
	f.call("POST", "/apps", `{"name":"removed","mode":"completion"}`, 422)
	f.call("POST", "/apps", `{"name":"removed","mode":"not-an-app"}`, 422)
	item := f.call("POST", "/apps", `{"name":"Demo 50%","mode":"workflow","description":"new"}`, 201)
	id := item["id"].(string)
	path := "/apps/" + id
	if item["api_base_url"] != "https://api.example.test/v1" || item["site"].(map[string]any)["app_base_url"] != "https://web.example.test" || item["maintainer"] != f.account || item["workflow"] != nil {
		t.Fatal(item)
	}
	f.call("POST", "/apps", `{"name":"Demo 5000","mode":"agent-chat"}`, 201)
	other := f.call("POST", "/apps", `{"name":"Chat","mode":"chat"}`, 201)
	f.call("POST", path+"/star", "", 200)
	for query, count := range map[string]int{"": 3, "?limit=1&page=2": 3, "?limit=1&page=99": 3, "?mode=chat": 1, "?name=" + url.QueryEscape("50%"): 1, "?published=false": 1, "/starred": 1, "?creator_ids=" + uuid.NewString(): 0} {
		page := f.call("GET", "/apps"+query, "", 200)
		if page["total"] != float64(count) {
			t.Error(query, page)
		}
	}
	f.call("DELETE", path+"/star", "", 200)
	f.call("GET", "/apps?limit=101", "", 422)
	f.call("GET", "/apps/recent", "", 200)
	doc := f.call("PUT", path, `{"name":"Renamed","icon":"🌲","description":"改名","max_active_requests":3}`, 200)
	if doc["name"] != "Renamed" || doc["icon"] != "🌲" || doc["max_active_requests"] != float64(3) {
		t.Fatal(doc)
	}
	f.call("POST", path+"/name", `{"name":"Latest"}`, 200)
	f.call("POST", path+"/site-enable", `{"enable_site":false}`, 200)
	key := f.call("POST", path+"/api-keys", "", 201)
	token := key["token"].(string)
	if f.service(token, 200)["id"] != id {
		t.Fatal("token scope")
	}
	f.call("POST", path+"/api-enable", `{"enable_api":false}`, 200)
	if f.service(token, 403)["code"] != "app_api_disabled" {
		t.Fatal("not disabled")
	}
	f.call("POST", path+"/api-enable", `{"enable_api":true}`, 200)
	f.call("DELETE", "/apps/"+other["id"].(string)+"/api-keys/"+key["id"].(string), "", 404)
	f.service(token, 200)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor'")
	f.call("DELETE", path+"/api-keys/"+key["id"].(string), "", 403)
	f.call("POST", path+"/api-enable", `{"enable_api":false}`, 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal'")
	f.call("POST", path+"/api-keys", "", 403)
	f.call("POST", "/apps", `{}`, 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner'")
	f.call("DELETE", path+"/api-keys/"+key["id"].(string), "", 204)
	f.service(token, 401)
	f.call("DELETE", path, "", 204)
	f.call("GET", path, "", 404)
}

func TestConvertChatAccess(t *testing.T) {
	f := setup(t)
	id := f.call("POST", "/apps", `{"name":"Source","mode":"chat"}`, 201)["id"].(string)
	path := "/apps/" + id + "/convert-to-workflow"
	pgtest.Exec(t, f.db, "UPDATE app_model_configs SET pre_prompt='Reply' WHERE app_id=$1", id)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal'")
	f.call("POST", path, "{}", 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor'")
	access := &rosterAccess{denied: true}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = access
	f.call("POST", path, "{}", 403)
	if access.kind != "app" || access.scene != "app_edit" || access.id != id {
		t.Fatal(access)
	}
	access.denied = false
	f.call("POST", "/apps/"+uuid.NewString()+"/convert-to-workflow", "{}", 404)
	result := f.call("POST", path, "{}", 200)
	if access.creator != f.account || access.resource != result["new_app_id"] || access.resource == id {
		t.Fatal("creator binding", result, access)
	}
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM apps").Scan(&n); err != nil || n != 2 {
		t.Fatal("unauthorized conversion", n, err)
	}
}

func TestExistingTextGeneratorIsReadOnly(t *testing.T) {
	f := setup(t)
	id := f.call("POST", "/apps", `{"name":"Original","mode":"chat"}`, 201)["id"].(string)
	pgtest.Exec(t, f.db, "UPDATE apps SET mode='completion' WHERE id=$1", id)
	pgtest.Exec(t, f.db, "UPDATE app_model_configs SET pre_prompt='Keep this' WHERE app_id=$1", id)
	path := "/apps/" + id
	for _, endpoint := range []string{"/apps", "/apps?mode=completion"} {
		page := f.call("GET", endpoint, "", 200)
		if page["total"] != float64(1) || page["data"].([]any)[0].(map[string]any)["mode"] != "completion" {
			t.Fatal(page)
		}
	}
	f.call("PUT", path, `{"name":"Overwrite"}`, 403)
	// The runtime settings API does not expose this archived mode.
	f.call("POST", path+"/api-keys", "", 404)
	f.call("DELETE", path, "", 404)
	result := f.call("GET", path, "", 200)
	if result["name"] != "Original" || result["model_config"].(map[string]any)["pre_prompt"] != "Keep this" {
		t.Fatal(result)
	}
}
