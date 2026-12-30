package transport_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type appNetworkService struct {
	*networkService
	saved           *commercial.NetworkBinding
	change          commercial.NetworkBindingEdit
	details, status int
}

func (s *appNetworkService) NetworkBinding(_ context.Context, t commercial.NetworkTarget) (commercial.NetworkAppPolicy, error) {
	s.target = t
	s.details++
	return commercial.NetworkAppPolicy{Entitled: s.entitled, Effective: true, Binding: s.saved}, s.serviceErr
}
func (s *appNetworkService) UpdateNetworkBinding(ctx context.Context, t commercial.NetworkTarget, v commercial.NetworkBindingEdit) (commercial.NetworkAppPolicy, error) {
	s.change = v
	return s.NetworkBinding(ctx, t)
}
func (s *appNetworkService) NetworkStatus(_ context.Context, t commercial.NetworkTarget) (commercial.NetworkAppStatus, error) {
	s.target = t
	s.status++
	return commercial.NetworkAppStatus{Entitled: s.entitled, Configured: true, Enabled: true, Points: []string{"webapp", "mcp", "trigger", "webapp"}}, s.serviceErr
}

func TestNetworkAppJourney(t *testing.T) {
	f, jar, base := networkFixture(t)
	tenant, app, group := base.group.Tenant, uuid.NewString(), base.group.ID
	s := &appNetworkService{networkService: base, saved: &commercial.NetworkBinding{Tenant: tenant, App: app, Group: &group, Enabled: true, Version: 2, Points: []string{"mcp", "trigger"}}}
	f.auth.SaaS = s
	path := "/console/api/apps/" + app + "/network-access-group"
	f.expect("GET", path, "", jar, 404)
	if s.details != 0 {
		t.Fatal("unavailable app reached policy service")
	}
	pgtest.Exec(t, f.db, `insert into apps(id,tenant_id,name,mode,enable_site,enable_api)values($1,$2,'Test','workflow',true,true)`, app, tenant)
	get := func() map[string]any { return payload(f.expect("GET", path, "", jar, 200)) }
	for _, tt := range []struct {
		mode               string
		available, visible int
	}{
		{"workflow", 4, 2}, {"chat", 3, 1}, {"advanced-chat", 3, 1}, {"agent-chat", 3, 1}, {"agent", 2, 0},
	} {
		pgtest.Exec(t, f.db, "update apps set mode=$2 where id=$1", app, tt.mode)
		v := get()
		b := v["binding"].(map[string]any)
		if v["app_id"] != app || v["tenant_id"] != tenant || len(v["available_access_points"].([]any)) != tt.available || v["effective_enabled"] != (tt.visible > 0) || b["enabled"] != true || b["group_id"] != group || len(b["access_points"].([]any)) != tt.visible {
			t.Fatal(tt, v)
		}
	}
	if !slices.Equal(s.saved.Points, []string{"mcp", "trigger"}) {
		t.Fatal("saved access points overwritten")
	}
	body := fmt.Sprintf(`{"enabled":true,"policyId":%q,"accessPoints":["webapp"],"expected_version":2}`, group)
	for _, bad := range []string{`{}`, `{"enabled":false,"access_points":[],"expected_version":1}`, strings.Replace(body, "true", "null", 1), strings.Replace(body, "webapp", "other", 1), strings.Replace(body, `"webapp"`, `"webapp","webapp"`, 1), strings.Replace(body, `["webapp"]`, "[]", 1), strings.Replace(body, group, "malformed", 1)} {
		f.expect("PUT", path, bad, jar, 422)
	}
	if v := payload(f.expect("PUT", path, strings.Replace(body, "webapp", "trigger", 1), jar, 400)); v["code"] != "network_access_unsupported_access_points" {
		t.Fatal(v)
	}
	s.saved.Points = []string{"webapp"}
	pgtest.Exec(t, f.db, "update tenant_account_joins set role='editor' where tenant_id=$1", tenant)
	if v := payload(f.expect("PUT", path, body, jar, 200)); len(v) != 3 || v["effective_enabled"] != true || s.change.Group == nil || *s.change.Group != group || s.change.Version != 2 || s.target.App != app || s.target.Tenant != tenant {
		t.Fatal(v, s.change)
	}
	s.saved.Points = []string{"webapp", "webapp"}
	f.expect("GET", path, "", jar, 502)
	s.saved.Points = []string{"webapp"}
	s.plan = "sandbox"
	if v := get(); v["entitled"] != false || v["effective_enabled"] != false {
		t.Fatal(v)
	}
	f.expect("PUT", path, body, jar, 403)
	s.plan = "team"
	s.saved.Enabled = false
	s.saved.Group = nil
	s.saved.Points = nil
	f.expect("PUT", path, `{"enabled":false,"group_id":null,"access_points":[],"expected_version":0}`, jar, 200)
	if s.change.Enabled || s.change.Group != nil || s.change.Points == nil {
		t.Fatal(s.change)
	}
	s.saved = nil
	if v := get(); v["binding"] != nil || v["effective_enabled"] != false {
		t.Fatal(v)
	}
	pgtest.Exec(t, f.db, "update tenant_account_joins set role='normal' where tenant_id=$1", tenant)
	n := s.details
	f.expect("GET", path, "", jar, 403)
	f.expect("PUT", path, body, jar, 403)
	status := payload(f.expect("GET", path+"/status", "", jar, 200))
	if s.details != n || s.status != 1 || len(status) != 5 || status["available_count"] != float64(2) || status["covered_count"] != float64(1) || status["configured"] != true || status["enabled"] != true {
		t.Fatal(status)
	}
	pgtest.Exec(t, f.db, "update tenant_account_joins set role='dataset_operator' where tenant_id=$1", tenant)
	f.expect("GET", path+"/status", "", jar, 403)
}
