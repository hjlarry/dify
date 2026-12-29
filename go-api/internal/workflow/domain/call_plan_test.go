package domain_test

import (
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestTemporaryGrantChanges(t *testing.T) {
	type m = map[string]any
	original := m{"provider_id": "demo", "provider_type": "plugin", "tool_name": "lookup", "credential_id": "default"}
	v := domain.TemporaryConfig{Tools: []domain.TemporaryGrant{{Config: original, Name: "lookup", Credential: "selected", Installation: "demo:1"}}}
	soul, err := v.Soul()
	if err != nil {
		t.Fatal(err)
	}
	ops, err := soul.AgentTools(nil)
	if err != nil || len(ops) != 1 || ops[0].Credential != "selected" || original["credential_ref"] != nil {
		t.Fatal("wrong credential pin", err)
	}
	verified := m{"name": "lookup", "credential_id": "selected", "plugin_installation": "demo:1"}
	if err = v.CheckGrants([]m{verified}); err != nil {
		t.Fatal(err)
	}
	for _, change := range []m{
		{"name": "other", "credential_id": "selected", "plugin_installation": "demo:1"},
		{"name": "lookup", "credential_id": "another", "plugin_installation": "demo:1"},
		{"name": "lookup", "credential_id": "selected", "plugin_installation": "demo:2"},
		{"name": "lookup", "credential_id": "selected", "plugin_installation": "demo:1", "connection_id": "other"},
	} {
		if err = v.CheckGrants([]m{change}); !errors.Is(err, domain.ErrToolGrantChanged) {
			t.Fatal(err)
		}
	}
	if v.CheckGrants(nil) == nil || v.CheckGrants([]m{verified, verified}) == nil {
		t.Fatal("changed authority accepted")
	}
}
