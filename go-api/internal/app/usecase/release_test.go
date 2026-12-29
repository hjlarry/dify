package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type releaseResources struct {
	models []provider.Target
	tools  []string
	scope  provider.Scope
	err    error
}

func (c *releaseResources) CheckModel(_ context.Context, sc provider.Scope, target provider.Target) error {
	c.models = append(c.models, target)
	c.scope = sc
	return c.err
}
func (c *releaseResources) CheckToolPolicy(_ context.Context, sc provider.Scope, name, id string) error {
	c.tools = append(c.tools, name+":"+id)
	c.scope = sc
	return c.err
}

func TestReleaseModelSelection(t *testing.T) {
	var doc domain.WorkflowDocument
	if err := json.Unmarshal([]byte(`{"graph":{"nodes":[
 {"id":"first","data":{"type":"llm","model_selector":["env","shared"],"model":{"provider":"p","name":"unused","mode":"chat"},"context":{"enabled":false},"prompt_template":[]}},
 {"id":"same","data":{"type":"llm","model_selector":["start","MODEL"],"model":{"provider":"demo","name":"selected","mode":"chat"},"context":{"enabled":false},"prompt_template":[]}},
 {"id":"missing","data":{"type":"llm","model_selector":["env","other"],"model":{"provider":"p","name":"missing","mode":"chat"},"context":{"enabled":false},"prompt_template":[]}},
 {"id":"mode","data":{"type":"llm","model_selector":["env","shared"],"model":{"provider":"p","name":"missing","mode":"completion"},"context":{"enabled":false},"prompt_template":[]}}
 ]}}`), &doc); err != nil {
		t.Fatal(err)
	}
	doc.Environment = domain.Variables{{Name: "shared", Type: "llm", Value: map[string]any{"provider": "demo", "name": "selected", "mode": "chat"}}, {Name: "other", Type: "secret", Value: "sensitive"}}
	c := &releaseResources{}
	s := Service{Resources: c, Auth: &accounts.Console{}}
	scope := domain.Scope{Tenant: "space", Account: "author"}
	issues, err := s.WorkflowIssues(t.Context(), scope, "workflow", &doc)
	if err != nil || len(issues) != 2 || len(c.models) != 1 || c.models[0].Model != "selected" || c.models[0].Provider.String() != "langgenius/demo/demo" || c.scope.Tenant != "space" || c.scope.Account != "author" {
		t.Fatal(issues, c, err)
	}
	if issues[0].Code != "resource_unavailable" || issues[0].Severity != "warning" || *issues[0].NodeID != "missing" || !strings.Contains(issues[0].Message, "not an LLM variable") || *issues[1].NodeID != "mode" || !strings.Contains(issues[1].Message, "completion") {
		t.Fatal(issues)
	}
	c.err = errors.New("sensitive")
	issues, err = s.WorkflowIssues(t.Context(), scope, "workflow", &doc)
	b, _ := json.Marshal(issues)
	if err != nil || len(issues) != 4 || len(c.models) != 3 || strings.Contains(string(b), "sensitive") {
		t.Fatal(issues, c, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.WorkflowIssues(ctx, scope, "workflow", &doc); !errors.Is(err, context.Canceled) || len(c.models) != 3 {
		t.Fatal(err)
	}
}

func TestReleaseToolPolicy(t *testing.T) {
	var doc domain.WorkflowDocument
	if err := json.Unmarshal([]byte(`{"graph":{"nodes":[
 {"id":"a","data":{"type":"tool","provider_id":"weather","credential_id":"id"}},
 {"id":"b","data":{"type":"tool","provider_id":"weather","credential_source":"end_user","test_credential_id":"hidden"}},
 {"id":"c","data":{"type":"tool","provider_id":"weather","credential_source":"reuse_node","reuse_node_id":"b"}},
 {"id":"agent","data":{"type":"agent","agent_parameters":{"tools":{"value":[{"provider_name":"demo","credential_id":"agent-key"}]}}}}
 ]}}`), &doc); err != nil {
		t.Fatal(err)
	}
	c := &releaseResources{err: commercial.ErrCredentialDenied}
	s := Service{Resources: c, Auth: &accounts.Console{}}
	if result, err := s.resourceIssues(t.Context(), domain.Scope{}, &doc); len(result) != 0 || err != nil || len(c.tools) > 0 {
		t.Fatal(result, err)
	}
	s.Auth.Config.Edition = "ENTERPRISE"
	result, err := s.resourceIssues(t.Context(), domain.Scope{}, &doc)
	if err != nil || len(result) != 2 || *result[0].NodeID != "a" || *result[1].NodeID != "agent" || strings.Join(c.tools, ",") != "weather:id,demo:agent-key" {
		t.Fatal(result, err, c)
	}
}
