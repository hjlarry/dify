package httpclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestEnterprisePermissions(t *testing.T) {
	const account = "2d753473-eeb7-4d81-99a4-9ad1593f7ab9"
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "ee" {
			t.Error("missing inner key")
		}
		if strings.HasPrefix(r.URL.Path, "/policy/") && (r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("X-Inner-Account-Id") != "user") {
			t.Error("incorrect RBAC principal")
		}
		q := r.URL.Query()
		switch r.Method + " " + r.URL.Path {
		case "POST /inner/api/default-workspace/members":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["account_id"] != account {
				t.Error("incorrect default membership request")
			}
			_, _ = fmt.Fprint(w, `{"joined":false,"message":"not configured"}`)
		case "GET /inner/api/webapp/access-mode/id":
			switch app := q.Get("appId"); app {
			case "missing":
				_, _ = fmt.Fprint(w, `{}`)
			case "unavailable":
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				_, _ = fmt.Fprintf(w, `{"accessMode":%q}`, app)
			}
		case "GET /inner/api/webapp/permission":
			if q.Get("appId") != "a" {
				t.Error("wrong app ID")
			}
			switch q.Get("userId") {
			case "user":
				_, _ = fmt.Fprint(w, `{"result":true}`)
			case "blocked":
				_, _ = fmt.Fprint(w, `{"result":false}`)
			case "malformed":
				_, _ = fmt.Fprint(w, `{"result":"yes"}`)
			default:
				w.WriteHeader(503)
			}
		case "GET /inner/api/info":
			_, _ = fmt.Fprint(w, `{"license":{"status":"active"}}`)
		case "GET /inner/api/workspace/t/info":
			_, _ = fmt.Fprint(w, `{"WorkspaceMembers":{"used":2,"limit":3,"enabled":true}}`)
		case "GET /policy/inner/api/rbac/my-permissions":
			if q.Get("app_id") == "bad" {
				w.WriteHeader(403)
				return
			}
			_, _ = fmt.Fprint(w, `{"workspace":{"permission_keys":["app.create_and_management"]},"app":{"default_permission_keys":["app.read"],"overrides":[{"resource_id":"a","permission_keys":["app.edit"]}]}}`)
		case "POST /policy/inner/api/rbac/check-access":
			var req map[string]string
			if json.NewDecoder(r.Body).Decode(&req) != nil || !reflect.DeepEqual(req, map[string]string{"account_id": "user", "tenant_id": "t", "scene": "edit", "resource_type": "app", "resource_id": "a"}) {
				t.Errorf("scene %v", req)
			}
			_, _ = fmt.Fprint(w, `{"allowed":false}`)
		case "PUT /policy/inner/api/rbac/access-policies/creator-member-bindings":
			if q.Get("resource_type") != "app" || q.Get("app_id") == "" {
				t.Errorf("binding query %v", q)
			}
			_, _ = fmt.Fprint(w, `{"data":[{"tenant_id":"other","account_id":"user","resource_type":"app","resource_id":"a","access_policy_id":"other"},{"tenant_id":"t","account_id":"user","resource_type":"app","resource_id":"a","access_policy_id":"p"},{"tenant_id":"t","account_id":"user","resource_type":"app","resource_id":"a","access_policy_id":"p"}]}`)
		case "POST /policy/inner/api/rbac/apps/whitelist/members/batch":
			var req map[string]any
			expected := map[string]any{"data": []any{map[string]any{"app_id": "a", "account_ids": []any{"user"}, "policy_id": "p"}}}
			if json.NewDecoder(r.Body).Decode(&req) != nil || !reflect.DeepEqual(req, expected) {
				t.Errorf("wrong whitelist %v", req)
			}
			writes.Add(1)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("path %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cfg := config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL + "/inner/api/", RBACEnabled: true, EnterpriseRBACAPIURL: srv.URL + "/policy/inner/api", EnterpriseAPISecret: "ee"}
	_, p, err := httpclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, tc := range []struct {
		key, id     string
		allow, fail bool
	}{
		{"app.create_and_management", "", true, false}, {"app.edit", "a", true, false}, {"app.read", "a", false, false}, {"app.read", "b", true, false}, {"app.edit", "bad", false, true},
	} {
		ok, err := p.CheckPermission(ctx, "t", "user", tc.key, tc.id)
		if ok != tc.allow || (err != nil) != tc.fail {
			t.Errorf("permission %+v: %v %v", tc, ok, err)
		}
	}
	if ok, err := p.CheckAccess(ctx, "t", "user", "edit", "app", "a"); ok || err != nil {
		t.Errorf("denial %v %v", ok, err)
	}
	if err := p.SyncCreator(ctx, "t", "user", "app", "a"); err != nil {
		t.Fatal(err)
	}
	if err := p.SyncCreator(ctx, "t", "user", "app", "different"); err == nil || writes.Load() != 1 {
		t.Fatal("foreign creator policy accepted")
	}
	for _, app := range []string{"public", "private", "private_all", "sso_verified", "unsupported", "missing", "unavailable", ""} {
		mode, err := p.WebAppAccessMode(ctx, app)
		bad := app == "unsupported" || app == "missing" || app == "unavailable" || app == ""
		if bad && (err == nil || mode != "") || !bad && (err != nil || mode != app) {
			t.Errorf("app mode %s: %q %v", app, mode, err)
		}
	}
	for _, user := range []string{"user", "blocked", "malformed", "unavailable"} {
		ok, err := p.CheckAppAccess(ctx, "t", "a", user, "account")
		if ok != (user == "user") || (err != nil) != (user == "malformed" || user == "unavailable") {
			t.Errorf("%s app permission: %v %v", user, ok, err)
		}
	}
	if err := p.JoinDefaultWorkspace(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := p.JoinDefaultWorkspace(ctx, "invalid"); err == nil {
		t.Fatal("invalid default member")
	}
	if got, err := p.SystemInfo(ctx); err != nil || got["license"] == nil {
		t.Fatal(got, err)
	}
	if got, err := p.WorkspaceInfo(ctx, "t"); err != nil || got["WorkspaceMembers"] == nil {
		t.Fatal(got, err)
	}
	cfg.Edition = "COMMUNITY"
	cfg.EnterpriseAPIURL = ""
	_, p, err = httpclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.CheckPermission(ctx, "t", "user", "app.read", "a"); err != nil || ok {
		t.Error("RBAC setting was ignored")
	}
	for _, bad := range []config.Config{{Edition: "CLOUD"}, {Edition: "ENTERPRISE"}, {Edition: "COMMUNITY", RBACEnabled: true}, {Edition: "unknown"}} {
		if _, _, err := httpclient.New(bad); err == nil {
			t.Errorf("missing configuration accepted for %s", bad.Edition)
		}
	}
}

func TestAppVisibilityAndDeployment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/datasets/whitelist/resources":
			if r.Header.Get("X-Inner-Tenant-Id") != "tenant" || r.Header.Get("X-Inner-Account-Id") != "actor" {
				t.Error("missing dataset principal")
			}
			_, _ = fmt.Fprint(w, `{"unrestricted":false,"resource_ids":["space"]}`)
		case "GET /inner/api/rbac/agents/whitelist/resources":
			if r.Header.Get("X-Inner-Tenant-Id") != "tenant" || r.Header.Get("X-Inner-Account-Id") != "actor" {
				t.Error("missing Agent principal")
			}
			_, _ = fmt.Fprint(w, `{"unrestricted":false,"resource_ids":["agent-id"]}`)
		case "GET /inner/api/rbac/apps/whitelist/resources":
			if r.Header.Get("X-Inner-Tenant-Id") != "tenant" || r.Header.Get("X-Inner-Account-Id") != "actor" {
				t.Error("missing principal")
			}
			_, _ = fmt.Fprint(w, `{"unrestricted":false,"resource_ids":["visible"]}`)
		case "POST /inner/api/app-deploy/lifecycle/app-deletable":
			var in map[string]string
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			switch in["appId"] {
			case "used":
				_, _ = fmt.Fprint(w, `{"deletable":false}`)
			case "free":
				_, _ = fmt.Fprint(w, `{"deletable":true}`)
			default:
				_, _ = fmt.Fprint(w, `{}`)
			}
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	_, ee, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseEnabled: true, RBACEnabled: true, EnterpriseAPIURL: srv.URL, EnterpriseRBACAPIURL: srv.URL, EnterpriseAPISecret: "ee"})
	if err != nil {
		t.Fatal(err)
	}
	datasets, err := ee.DatasetWhitelist(t.Context(), "tenant", "actor")
	if err != nil || datasets.Unrestricted || !reflect.DeepEqual(datasets.IDs, []string{"space"}) {
		t.Fatal(datasets, err)
	}
	if agents, err := ee.AgentWhitelist(t.Context(), "tenant", "actor"); err != nil || agents.Unrestricted || !reflect.DeepEqual(agents.IDs, []string{"agent-id"}) {
		t.Fatal(agents, err)
	}
	list, err := ee.AppWhitelist(t.Context(), "tenant", "actor")
	if err != nil || list.Unrestricted || !reflect.DeepEqual(list.IDs, []string{"visible"}) {
		t.Fatal(list, err)
	}
	for _, id := range []string{"free", "used", "bad"} {
		ok, err := ee.AppDeletable(t.Context(), id)
		if ok != (id == "free") || (err != nil) != (id == "bad") {
			t.Error(id, ok, err)
		}
	}
}

func TestKnowledgeSpacePermissions(t *testing.T) {
	replies := map[string]string{
		"read":    `{"data":[{"control_space_id":"read","permission_keys":["dataset_readonly"]}]}`,
		"query":   `{"permissions":{"query":["dataset_retrieval_recall"]}}`,
		"other":   `{"items":[{"resource_id":"foreign","permission_keys":["dataset_readonly"]}]}`,
		"legacy":  `[{"resource_id":"legacy","permission_keys":["knowledge_space_query"]}]`,
		"invalid": `{"data":[{"control_space_id":"invalid","permission_keys":"yes"}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if r.Method != "POST" || r.URL.Path != "/inner/api/rbac/knowledge-fs/permission-keys/batch" || r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("X-Inner-Account-Id") != "user" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body["control_space_ids"]) != 1 {
			t.Error("wrong permission request")
			w.WriteHeader(400)
			return
		}
		if data, ok := replies[body["control_space_ids"][0]]; ok {
			_, _ = fmt.Fprint(w, data)
			return
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	_, p, err := httpclient.New(config.Config{Edition: "COMMUNITY", EnterpriseRBACAPIURL: srv.URL, EnterpriseAPISecret: "secret", RBACEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id              string
		query, ok, fail bool
	}{
		{"read", false, true, false}, {"read", true, false, false}, {"other", false, false, false},
		{"query", true, true, false}, {"query", false, false, false}, {"legacy", true, true, false},
		{"invalid", true, false, true}, {"down", true, false, true},
	} {
		ok, err := p.KnowledgeSpaceAccess(t.Context(), "t", "user", tc.id, tc.query)
		if ok != tc.ok || (err != nil) != tc.fail {
			t.Error(tc, ok, err)
		}
	}
}

func TestEnterpriseMCPIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/inner/api/mcp/verify-token" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" || r.URL.RawQuery != "" {
			t.Error("verify endpoint")
		}
		var in map[string]string
		if json.NewDecoder(r.Body).Decode(&in) != nil || in["app_id"] != "app" {
			t.Error("missing app")
		}
		switch in["token"] {
		case "valid":
			_, _ = fmt.Fprint(w, `{"email":"test@example.test"}`)
		case "empty":
			_, _ = fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(401)
			_, _ = fmt.Fprint(w, `{"reason":"sensitive"}`)
		}
	}))
	defer srv.Close()
	_, enterprise, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee"})
	if err != nil {
		t.Fatal(err)
	}
	email, err := enterprise.VerifyMCPIdentity(t.Context(), "valid", "app")
	if err != nil || email != "test@example.test" {
		t.Fatal(email, err)
	}
	for _, token := range []string{"empty", "bad", ""} {
		if email, err := enterprise.VerifyMCPIdentity(t.Context(), token, "app"); email != "" || err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal(email, err)
		}
	}
}

func TestExternalAppProtocol(t *testing.T) {
	const app = "a0f78be9-673b-4fe8-a14f-356b1f189906"
	const tenant = "612e814a-626b-45c7-98b5-ba257271e512"
	var invalid atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "enterprise-test" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/sso/app/last-update-time":
			if invalid.Load() {
				_, _ = fmt.Fprint(w, `"2026-07-01T12:00:00"`)
				return
			}
			_, _ = fmt.Fprint(w, `"2026-07-01T12:00:00.123456789+08:00"`)
		case "POST /inner/api/webapp/externally-accessible-apps":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]any{"page": float64(2), "limit": float64(3), "name": "example", "mode": "chat"}) {
				t.Error(body, err)
			}
			if invalid.Load() {
				_, _ = fmt.Fprint(w, `{"data":[{"appId":"unknown"}],"total":4}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"appId":%q,"tenantId":%q}],"total":4,"hasMore":false}`, app, tenant)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	_, e, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: server.URL, EnterpriseAPISecret: "enterprise-test"})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := e.AppSSOChangedAt(t.Context())
	if err != nil || t1.UTC().Hour() != 4 || t1.Nanosecond() != 123456789 {
		t.Fatal(t1, err)
	}
	rows, total, err := e.ExternalApps(t.Context(), 2, 3, "chat", "example")
	if err != nil || total != 4 || len(rows) != 1 || rows[0].ID != app || rows[0].Tenant != tenant {
		t.Fatal(rows, total, err)
	}
	invalid.Store(true)
	if _, err = e.AppSSOChangedAt(t.Context()); err == nil {
		t.Fatal("accepted time without time zone")
	}
	if _, _, err = e.ExternalApps(t.Context(), 2, 3, "chat", "example"); err == nil {
		t.Fatal("accepted malformed app")
	}
}

func TestKnowledgeSpaceBatch(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string][]string
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid body")
			w.WriteHeader(400)
			return
		}
		ids := req["control_space_ids"]
		calls++
		switch ids[0] {
		case "duplicate":
			_, _ = fmt.Fprint(w, `[{"resource_id":"duplicate"},{"control_space_id":"duplicate"}]`)
		case "conflict":
			_, _ = fmt.Fprint(w, `[{"resource_id":"conflict","control_space_id":"other"}]`)
		case "0":
			if len(ids) != 500 || ids[499] != "499" {
				t.Error("unexpected chunk", len(ids))
			}
			_, _ = fmt.Fprint(w, `{"data":[{"resource_id":"0","permission_keys":["dataset_readonly"]},{"control_space_id":"1","permission_keys":["dataset_retrieval_recall"]},{"resource_id":"outside","permission_keys":["dataset_readonly"]}]}`)
		case "500":
			if len(ids) != 1 {
				t.Error("tail", len(ids))
			}
			_, _ = fmt.Fprint(w, `{"permissions":{"500":["knowledge_space_read"]}}`)
		default:
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	_, p, err := httpclient.New(config.Config{Edition: "COMMUNITY", EnterpriseRBACAPIURL: srv.URL, EnterpriseAPISecret: "test", RBACEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	access, err := p.KnowledgeSpaceBatch(t.Context(), "t", "user", ids, false)
	if err != nil || !access["0"] || access["1"] || access["2"] || access["outside"] || !access["500"] || len(access) != 501 || calls != 2 {
		t.Fatal(err, len(access), calls)
	}
	for _, id := range []string{"duplicate", "conflict", ""} {
		if _, err = p.KnowledgeSpaceBatch(t.Context(), "t", "user", []string{id}, false); err == nil {
			t.Fatal(id)
		}
	}
}

func TestEnterpriseDeviceSSO(t *testing.T) {
	const login = "https://idp.example/auth?callback=abc%2Fd&state=XYZ"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.RequestURI() != "/inner/api/device-flow/sso-initiate" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" {
			t.Error("wrong enterprise SSO request")
			w.WriteHeader(400)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["signed_state"] == "" {
			t.Error("wrong state")
			w.WriteHeader(400)
			return
		}
		switch state := body["signed_state"]; state {
		case "ok":
			_ = json.NewEncoder(w).Encode(map[string]string{"url": login})
		case "missing":
			_, _ = fmt.Fprint(w, `{}`)
		case "redirect":
			http.Redirect(w, r, "/should-never-follow", http.StatusTemporaryRedirect)
		case "busy":
			w.WriteHeader(503)
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"url": state})
		}
	}))
	defer srv.Close()
	_, p, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.InitiateDeviceSSO(t.Context(), "ok")
	if got != login || err != nil {
		t.Fatal(got, err)
	}
	bad := []string{"missing", "redirect", "busy", "file:///idp", "//idp", "https://user@idp", "https://idp\\@other", "https://idp/\nset-cookie:x"}
	for _, state := range append(bad, "") {
		if got, err := p.InitiateDeviceSSO(t.Context(), state); err == nil || got != "" {
			t.Errorf("%q: %q %v", state, got, err)
		}
	}
	if int(calls.Load()) != 1+len(bad) {
		t.Fatal(calls.Load())
	}
}
