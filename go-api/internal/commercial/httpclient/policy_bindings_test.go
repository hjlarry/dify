package httpclient_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestBindingScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Inner-Tenant-Id") != "t" || r.Header.Get("X-Inner-Account-Id") != "me" {
			t.Error("actor or workspace")
		}
		q := r.URL.Query()
		if q.Get("dataset_id") != "d" {
			t.Error(q)
		}
		switch r.URL.Path {
		case "/inner/api/rbac/datasets/access-policy":
			_, _ = fmt.Fprint(w, `{"resource_id":"other","items":[]}`)
		case "/inner/api/rbac/datasets/access-policy/role-bindings":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"b","tenant_id":"t","resource_type":"dataset","resource_id":"d","access_policy_id":"other","role_id":"r"}]}`)
		case "/inner/api/rbac/datasets/access-policy/member-bindings":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"b","tenant_id":"other","resource_type":"dataset","resource_id":"d","access_policy_id":"p","account_id":"a"}]}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	_, e, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: srv.URL, EnterpriseAPISecret: "local"})
	if err != nil {
		t.Fatal(err)
	}
	target := commercial.AccessTarget{Actor: "me", Tenant: "t", Kind: "dataset", Resource: "d"}
	ctx := t.Context()
	if _, err = e.AccessMatrix(ctx, target, commercial.RoleQuery{}); err == nil {
		t.Fatal("wrong resource")
	}
	if _, err = e.PolicyRoles(ctx, target, "p"); err == nil {
		t.Fatal("wrong policy")
	}
	if _, err = e.PolicyMembers(ctx, target, "p"); err == nil {
		t.Fatal("wrong tenant")
	}
	target.Resource = ""
	if err = e.RemoveResourceMembers(ctx, target, "p", []string{"a"}); err == nil {
		t.Fatal("resource missing")
	}
}
