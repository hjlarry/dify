package transport_test

import (
	"context"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type releaseCatalog struct {
	check func()
}

func (c releaseCatalog) AgentToolCandidates(context.Context, string) ([]provider.Object, error) {
	return []provider.Object{{"provider_type": "api", "provider_id": "xy"}}, nil
}
func (c releaseCatalog) AgentDeclarations(ctx context.Context, sc provider.Scope, kind, id string) (provider.AgentCatalog, error) {
	if sc.Tenant == "" || sc.Account == "" || kind != "api" || id != "xy" {
		return provider.AgentCatalog{}, provider.ErrMissing
	}
	c.check()
	return provider.AgentCatalog{ID: id, Actions: []provider.AgentAction{{Name: "lookup"}}}, nil
}

func TestWorkflowAgentPublicationChecks(t *testing.T) {
	f := setup(t)
	app, _, path := nodeEditor(t, f)
	save := func(extra string) {
		t.Helper()
		soul := strings.TrimSuffix(configuredAgent, "}") + "," + extra + "}"
		f.call("PUT", path, `{"variant":"workflow","save_strategy":"node_job_only","agent_soul":`+soul+`}`, 200)
	}
	save(`"prompt":{"system_prompt":"[\u00a7file:note:Guide\u00a7]"}`)
	publish := "/apps/" + app + "/workflows/publish"
	if out := f.call("POST", publish, "{}", 400); !strings.Contains(out["message"].(string), "file_ref_dangling") {
		t.Fatal(out)
	}
	const tools = `"tools":{"dify_tools":[{"provider_type":"api","provider_id":"xy"}]}`
	save(tools)
	if out := f.call("POST", publish, "{}", 400); !strings.Contains(out["message"].(string), "agent_tool_catalog_unavailable") {
		t.Fatal(out)
	}
	calls := 0
	svc := usecase.Service{Apps: f.store, Auth: f.auth, AgentTools: releaseCatalog{check: func() {
		calls++
		if calls == 1 {
			save(tools + `,"config_note":"changed during validation"`)
		}
	}}}
	sc := domain.Scope{Account: f.account, Tenant: f.tenant, App: app}
	if _, err := svc.Publish(t.Context(), sc, domain.Mark{}); err == nil || !strings.Contains(err.Error(), "Agent tools changed during validation") {
		t.Fatal(err)
	}
	if _, err := svc.Publish(t.Context(), sc, domain.Mark{}); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
}
