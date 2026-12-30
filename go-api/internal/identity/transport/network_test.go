package transport_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const groupsPath = "/console/api/workspaces/current/network-access-groups"

type networkService struct {
	commercial.CommunityPorts
	plan                string
	entitled            bool
	planErr, serviceErr error
	group               commercial.NetworkGroup
	target              commercial.NetworkTarget
	edit                commercial.NetworkGroupEdit
	plans, calls        int
	deletedVersion      int64
}

func (s *networkService) Subscription(_ context.Context, tenant string, exclude bool) (commercial.TenantEntitlements, error) {
	s.plans++
	if !exclude || tenant != s.group.Tenant {
		return commercial.TenantEntitlements{}, errors.New("wrong subscription request")
	}
	return commercial.TenantEntitlements{Plan: s.plan}, s.planErr
}
func (s *networkService) NetworkGroups(_ context.Context, t commercial.NetworkTarget) (commercial.NetworkGroupList, error) {
	s.calls++
	s.target = t
	return commercial.NetworkGroupList{Tenant: t.Tenant, Entitled: s.entitled, Groups: []commercial.NetworkGroup{s.group}}, s.serviceErr
}
func (s *networkService) NetworkGroup(_ context.Context, t commercial.NetworkTarget) (commercial.NetworkGroup, error) {
	s.calls++
	s.target = t
	return s.group, s.serviceErr
}
func (s *networkService) SaveNetworkGroup(ctx context.Context, t commercial.NetworkTarget, v commercial.NetworkGroupEdit) (commercial.NetworkGroup, error) {
	s.edit = v
	return s.NetworkGroup(ctx, t)
}
func (s *networkService) DeleteNetworkGroup(_ context.Context, t commercial.NetworkTarget, v int64) (bool, error) {
	s.target = t
	s.deletedVersion = v
	s.calls++
	return true, s.serviceErr
}

func networkFixture(t *testing.T) (*consoleFixture, cookies, *networkService) {
	t.Helper()
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	s := &networkService{plan: "team", entitled: true, group: commercial.NetworkGroup{ID: uuid.NewString(), Tenant: who["tenant"].(string), Name: "Office", CIDRs: []string{"192.0.2.0/24"}, Version: 4, Used: 1, Enforcing: 1, AppIDs: []string{}}}
	f.auth.SaaS = s
	return f, jar, s
}

func TestNetworkGroupJourney(t *testing.T) {
	f, jar, s := networkFixture(t)
	tenant := s.group.Tenant
	owner := payload(f.expect("GET", "/identity", "", jar, 200))["account"]
	id1, id2 := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `insert into apps(id,tenant_id,name,mode,enable_site,enable_api)values($1,$3,'A','chat',true,true),($2,$3,'B','workflow',true,true)`, id1, id2, tenant)
	s.group.AppIDs = []string{id2, uuid.NewString(), id1}
	s.group.Used = 3
	item := groupsPath + "/" + s.group.ID
	list := func(status int) map[string]any { return payload(f.expect("GET", groupsPath, "", jar, status)) }
	if v := list(200); v["tenant_id"] != tenant || v["entitled"] != true || s.target.Actor != owner || s.target.Tenant != tenant {
		t.Fatal(v)
	}
	one := payload(f.expect("GET", item, "", jar, 200))["group"].(map[string]any)
	apps := one["apps"].([]any)
	if len(apps) != 2 || apps[0].(map[string]any)["name"] != "B" || apps[1].(map[string]any)["id"] != id1 || len(one["app_ids"].([]any)) != 3 || one["used_by_count"] != float64(3) {
		t.Fatal(one)
	}
	const body = `{"name":"Office","allowed_cidrs":["192.0.2.0/24"]}`
	f.expect("POST", groupsPath, body, jar, 201)
	if s.edit.Name != "Office" || len(s.edit.CIDRs) != 1 || s.target.Group != "" {
		t.Fatal(s.edit, s.target)
	}
	f.expect("PUT", item, body, jar, 422)
	f.expect("PUT", item, `{"name":"Office","allowed_cidrs":["192.0.2.0/24"],"expected_version":4}`, jar, 200)
	if s.edit.Version != 4 || s.target.Group != s.group.ID {
		t.Fatal(s.edit, s.target)
	}
	for _, invalid := range []string{`{"name":"x","allowed_cidrs":[]}`, `{"name":"x","allowed_cidrs":[null]}`, strings.Replace(body, "Office", strings.Repeat("字", 101), 1)} {
		f.expect("POST", groupsPath, invalid, jar, 422)
	}
	f.expect("DELETE", item+"?expected_version=0", "", jar, 422)
	if v := payload(f.expect("DELETE", item+"?expected_version=3", "", jar, 200)); s.deletedVersion != 3 || v["deleted"] != true {
		t.Fatal(v)
	}
	s.serviceErr = commercial.ErrNetworkConflict
	if v := payload(f.expect("DELETE", item+"?expected_version=2", "", jar, 409)); v["code"] != "network_access_version_conflict" {
		t.Fatal(v)
	}
	s.serviceErr = nil
	s.plan = "sandbox"
	if v := list(200); v["entitled"] != false || v["groups"].([]any)[0].(map[string]any)["enforcing_count"] != float64(0) {
		t.Fatal(v)
	}
	f.expect("POST", groupsPath, body, jar, 403)
	s.planErr = errors.New("billing unavailable")
	list(503)
	s.entitled = false
	n := s.plans
	list(200)
	if s.plans != n {
		t.Fatal("entitlement false still queried billing")
	}
}

func TestNetworkIPAndPermissions(t *testing.T) {
	f, jar, s := networkFixture(t)
	const current = groupsPath + "/current-ip"
	check := groupsPath + "/" + s.group.ID + "/check-current-ip"
	f.expect("GET", current, "", jar, 503)
	s.serviceErr = commercial.ErrNetworkMissing
	f.expect("GET", check, "", jar, 404)
	s.serviceErr = nil
	f.auth.Config.TrustedProxyCIDRs = "203.0.113.0/24"
	w := f.expect("GET", current, "", jar, 200)
	if w.Header().Get("Cache-Control") != "no-store" || payload(w)["client_ip"] != "192.0.2.1" {
		t.Fatal(w.Body)
	}
	w = f.expect("GET", check, "", jar, 200)
	v := payload(w)
	if w.Header().Get("Cache-Control") != "no-store" || v["allowed"] != true || v["policy_version"] != float64(4) || s.plans != 0 {
		t.Fatal(v)
	}
	s.group.CIDRs = []string{"192.0.2.0/24", "bad"}
	f.expect("GET", check, "", jar, 503)
	setRole := func(role string) {
		pgtest.Exec(t, f.db, "update tenant_account_joins set role=$1 where tenant_id=$2", role, s.group.Tenant)
	}
	setRole("editor")
	f.expect("GET", current, "", jar, 200)
	f.expect("POST", groupsPath, "", jar, 403)
	setRole("normal")
	n := s.calls
	f.expect("GET", check, "", jar, 403)
	f.expect("GET", current, "", jar, 403)
	if s.calls != n {
		t.Fatal("unauthorized request reached policy service")
	}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = billingAccess{scene: "ip_policy_view"}
	f.expect("GET", current, "", jar, 200)
	f.expect("POST", groupsPath, "", jar, 403)
	f.auth.Enterprise = billingAccess{scene: "ip_policy_manage"}
	f.expect("GET", current, "", jar, 403)
	f.expect("DELETE", groupsPath+"/"+s.group.ID+"?expected_version=3", "", jar, 200)
}
