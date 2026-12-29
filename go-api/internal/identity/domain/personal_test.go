package domain

import "testing"

func TestPersonalScopeDomains(t *testing.T) {
	const a = "00000000-0000-7000-8000-000000000002"
	const b = "00000000-0000-7000-8000-000000000003"
	s := PersonalScopes{ResourceMode: "selected", Resources: []PersonalRef{{"dataset", b}, {"app", a}, {"app", a}}, WorkspaceMode: "selected", Workspaces: []string{b, a, b}}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := s.Fingerprint("测试&🗝", 90)
	if err != nil || fingerprint != "e70b7c9ce0b50c875c1e091599066f6cbbd2707eddbf7ef032148557a83898e5" {
		t.Fatal(fingerprint, err)
	}
	s.WorkspaceMode = "none"
	s.Workspaces = nil
	grant := PersonalGrant{PersonalScopes: s, ResourceWorkspaces: []string{b}}
	if !grant.DiscoversWorkspace(b) || grant.AllowsWorkspace(b) || !grant.AllowsResource("app", a) || grant.AllowsResource("app", b) || grant.AllowsResource("dataset", a) {
		t.Fatal("mixed scope domains")
	}
	if (&PersonalScopes{ResourceMode: "none", WorkspaceMode: "none"}).Normalize() != nil {
		t.Fatal("identity only")
	}
	for _, bad := range []PersonalScopes{
		{ResourceMode: "selected", WorkspaceMode: "all"},
		{ResourceMode: "none", WorkspaceMode: "all", Workspaces: []string{a}},
		{ResourceMode: "all", WorkspaceMode: "none", Resources: []PersonalRef{{"app", a}}},
		{ResourceMode: "selected", WorkspaceMode: "none", Resources: []PersonalRef{{"unknown", a}}},
		{ResourceMode: "all", WorkspaceMode: "selected", Workspaces: []string{"oops"}},
	} {
		if bad.Normalize() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
