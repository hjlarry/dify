package httpclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestRoleBindings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := r.Header.Get("X-Inner-Account-Id")
		if r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" {
			t.Error("tenant binding")
		}
		if r.Method != "DELETE" && caller != "a" {
			t.Error("actor")
		}
		q := r.URL.Query()
		const role = `{"id":"r1","type":"","name":"Owner","category":"global_system_default","is_builtin":true,"role_tag":"owner","permission_keys":null}`
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/roles":
			if q.Get("page_number") != "1" || q.Get("results_per_page") != "100" || q.Get("dataset_operator_enabled") != "true" || q.Get("reverse") != "false" || q.Get("include_owner") != "1" || q.Get("language") != "zh" {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"data":[%s],"pagination":{"current_page":1,"total_count":1}}`, role)
		case "GET /inner/api/rbac/members/rbac-roles":
			if q.Get("account_id") == "other" {
				_, _ = fmt.Fprint(w, `{"account_id":"m","roles":[]}`)
				return
			}
			if q.Get("account_id") != "m" || q.Get("language") != "en" {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"account_id":"m","roles":[%s]}`, role)
		case "PUT /inner/api/rbac/members/rbac-roles":
			var in map[string][]string
			if q.Get("account_id") != "m" || json.NewDecoder(r.Body).Decode(&in) != nil || !reflect.DeepEqual(in["role_ids"], []string{"r1"}) {
				t.Error("role update")
			}
			_, _ = fmt.Fprintf(w, `{"account_id":"m","roles":[%s]}`, role)
		case "DELETE /inner/api/rbac/members/rbac-bindings":
			if caller != "m" || q.Get("account_id") != "m" {
				t.Error("wrong member")
			}
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, e, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee", RBACEnabled: true, DatasetOperators: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	one := 1
	out, err := e.WorkspaceRoles(ctx, "t", "a", commercial.RoleQuery{Page: 1, Limit: 100, Reverse: new(bool), IncludeOwner: &one, Language: "zh"})
	if err != nil || len(out.Data) != 1 || !out.Data[0].System() || out.Data[0].Tag != "owner" || out.Data[0].Keys == nil || out.Pagination.Total != 1 {
		t.Fatal(out, err)
	}
	for _, target := range []string{"", "other"} {
		if _, err = e.BoundRoles(ctx, "t", "a", target, "en"); err == nil {
			t.Fatal("accepted unbound role result")
		}
	}
	roles, err := e.BoundRoles(ctx, "t", "a", "m", "en")
	if err != nil || !reflect.DeepEqual(out.Data, roles.Roles) {
		t.Fatal(roles, err)
	}
	if updated, err := e.ReplaceRoles(ctx, "t", "a", "m", "", []string{"r1"}); err != nil || !reflect.DeepEqual(updated, roles) {
		t.Fatal(updated, err)
	}
	if err = e.DeleteBindings(ctx, "t", "m"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspacePolicy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" {
			t.Error("policy request")
		}
		switch r.URL.Path {
		case "/inner/api/workspaces/a/permission":
			_, _ = fmt.Fprint(w, `{"permission":{"workspaceId":"a","allowOwnerTransfer":true}}`)
		case "/inner/api/workspaces/b/permission":
			_, _ = fmt.Fprint(w, `{"permission":{"workspaceId":"a","allowMemberInvite":true}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	_, e, err := httpclient.New(config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee", EnterpriseEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.WorkspacePolicy(t.Context(), "a")
	if err != nil || v.Tenant != "a" || v.AllowInvite || !v.AllowTransfer {
		t.Fatal(v, err)
	}
	for _, tenant := range []string{"b", "", "../a"} {
		if _, err = e.WorkspacePolicy(t.Context(), tenant); err == nil {
			t.Fatal(tenant)
		}
	}
}

func TestBatchRoleScope(t *testing.T) {
	for _, response := range []string{`{"one":[]}`, `{"one":[],"third":[]}`, `{"one":[{"tenant_id":"other","id":"x","name":"role"}],"two":[]}`, `null`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/inner/api/rbac/members/rbac-roles/batch" || r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("X-Inner-Account-Id") != "owner" {
				t.Error("unexpected batch scope")
			}
			_, _ = fmt.Fprint(w, response)
		}))
		_, port, err := httpclient.New(config.Config{Edition: "COMMUNITY", EnterpriseRBACAPIURL: server.URL, EnterpriseAPISecret: "test", RBACEnabled: true})
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		rows, err := port.BatchBoundRoles(t.Context(), "t", "owner", []string{"one", "two"})
		server.Close()
		if err == nil || len(rows) != 0 {
			t.Fatal("accepted incomplete or cross-workspace roles", response)
		}
	}
}
