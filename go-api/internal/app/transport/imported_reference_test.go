package transport_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestImportedAgentForeignReference(t *testing.T) {
	f := setup(t)
	other := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id) VALUES($1,gen_random_uuid(),'private-target','','','roster','agent_app',gen_random_uuid())`, other)
	yaml := `version: 0.7.0
kind: app
app: {name: Parent, mode: agent}
agent: {package_ref: a}
agent_packages:
  a:
    metadata: {name: Parent, role: test}
    soul:
      model: {model_provider: provider, model: chat, plugin_id: plugin}
      call_agents: [{kind: dify, agent_id: '` + other + `'}]
`
	result := f.importDSL(yaml, "", "", 200)
	sc := domain.Scope{Tenant: f.tenant, App: result["app_id"].(string)}
	agent, err := f.store.RosterAgentForApp(t.Context(), sc)
	if err != nil {
		t.Fatal(err)
	}
	path := "/agent/" + agent
	body := f.call("POST", path+"/publish", "{}", 400)
	data, _ := json.Marshal(body)
	if !strings.Contains(string(data), "invalid_call_agent") || strings.Contains(string(data), "private-target") {
		t.Fatal(body)
	}
	if draft := f.call("GET", path+"/composer", "", 200); draft["active_config_is_published"] != false {
		t.Fatal("published cross-workspace target")
	}
}
