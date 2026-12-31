package transport_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type roleSubscription struct {
	commercial.SaaSPort
	plan  string
	calls int
}

func (p *roleSubscription) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	p.calls++
	if p.plan == "" {
		return commercial.TenantEntitlements{}, errors.New("billing offline")
	}
	return commercial.TenantEntitlements{Plan: p.plan}, nil
}

// spec: workspace-rbac/cloud-billing-entitlement-failure-fails-closed-on-rbac-management-mutations
// spec: workspace-rbac/cloud-sandbox-rejects-rbac-management-mutations-while-allowing-reads
func TestRoleMutationPlan(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	plan := &roleSubscription{SaaSPort: f.auth.SaaS}
	f.auth.SaaS = plan
	withResourceRBAC(t, f, who["tenant"].(string), who["account"].(string), func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /inner/api/rbac/check-access":
			_, _ = fmt.Fprint(w, `{"allowed":true}`)
		case "GET /inner/api/rbac/my-permissions":
			_, _ = fmt.Fprint(w, `{"workspace":{"permission_keys":["workspace.role.manage"]}}`)
		case "GET /inner/api/rbac/roles", "GET /inner/api/rbac/access-policies":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "GET /inner/api/rbac/role-permissions/catalog":
			_, _ = fmt.Fprint(w, `{"groups":[]}`)
		default:
			t.Error("unexpected RBAC call", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	id := uuid.NewString()
	for _, tc := range []struct {
		plan   string
		status int
	}{{"sandbox", 403}, {"", 503}} {
		plan.plan = tc.plan
		calls := plan.calls
		for _, path := range []string{"my-permissions", "roles", "access-policies", "role-permissions/catalog"} {
			f.expect("GET", accessBase+path, "", jar, 200)
		}
		if plan.calls != calls {
			t.Fatal("reads consulted billing")
		}
		mutate := func(method, path, body string) {
			t.Helper()
			before := plan.calls
			resp := payload(f.expect(method, accessBase+path, body, jar, tc.status))
			if plan.calls != before+1 || tc.status == 403 && resp["code"] != "paid_plan_required" {
				t.Fatal(method, path, resp, plan.calls)
			}
		}
		for _, collection := range []string{"roles", "access-policies"} {
			body := `{"name":"New"}`
			if collection == "access-policies" {
				body = `{"name":"New","resource_type":"app"}`
			}
			item := collection + "/" + id
			mutate("POST", collection, body)
			mutate("PUT", item, body)
			mutate("DELETE", item, "")
			mutate("POST", item+"/copy", "{}")
		}
		for _, op := range []string{"lock", "unlock"} {
			mutate("PUT", "access-policy-bindings/"+id+"/"+op, "")
		}
		mutate("PUT", "members/"+id+"/rbac-roles", fmt.Sprintf(`{"role_ids":[%q]}`, id))
		for _, kind := range []string{"apps", "datasets", "agents"} {
			item := kind + "/" + id
			mutate("PUT", "workspace/"+kind+"/access-policies/"+id+"/bindings", `{"role_ids":[]}`)
			mutate("PUT", item+"/whitelist", `{"automatic_include_workspace_members":false}`)
			mutate("PUT", item+"/users/"+id+"/access-policies", `{"access_policy_ids":[]}`)
			mutate("DELETE", item+"/access-policies/all/member-bindings", fmt.Sprintf(`{"account_ids":[%q]}`, id))
		}
	}
}

func testRoleEditions(t *testing.T, verify func(*testing.T, *consoleFixture, cookies)) {
	t.Helper()
	for _, edition := range []string{"COMMUNITY", "ENTERPRISE", "CLOUD"} {
		t.Run(edition, func(t *testing.T) {
			f := fixture(t)
			jar := f.setupEdition(edition)
			sub := &roleSubscription{SaaSPort: f.auth.SaaS, plan: "professional"}
			f.auth.SaaS = sub
			verify(t, f, jar)
			if (edition == "CLOUD") != (sub.calls > 0) {
				t.Fatal("unexpected billing queries", sub.calls)
			}
		})
	}
}
