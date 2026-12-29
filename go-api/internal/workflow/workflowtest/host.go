// Package workflowtest binds isolated database-backed hosts for workflow integration tests.
package workflowtest

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func Host(t *testing.T, daemon, key string) (*consoletest.Console, *workflow.Service) {
	t.Helper()
	c := consoletest.New(t, config.Config{PluginDaemonURL: daemon, PluginDaemonKey: key, PluginDaemonTimeout: 5 * time.Second})
	models, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	datasets := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{Models: models, Vault: models.Vault, Embedding: client, TokenCounter: client, Generator: client, RankClient: client})
	t.Cleanup(datasets.Close)
	c.Start()
	c.Login()
	runs := repo.Runs{Pool: c.Storage.PG}
	return c, &workflow.Service{Runs: runs, Admission: usecase.Admission{Store: runs}, Providers: models, Client: client, Knowledge: datasets, Cache: engine.NewCache(workflow.Compiler(), 16)}
}

func Request(t *testing.T, c *consoletest.Console, graph string) workflow.Request {
	t.Helper()
	app, user, id := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pool := c.Storage.PG
	pgtest.Exec(t, pool, `INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'App','workflow',true,true)`, app, c.Tenant, id)
	pgtest.Exec(t, pool, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','original',$5,'{}',now())`, id, c.Tenant, app, c.Account, graph)
	pgtest.Exec(t, pool, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','visitor')`, user, c.Tenant, app)
	return workflow.Request{Target: domain.Target{Principal: domain.Principal{Tenant: c.Tenant, User: user, App: app, Role: "end-user"}}, Session: "visitor", Origin: "service-api"}
}

func ReadFrames(t *testing.T, s *workflow.Service, o domain.RunOwner) ([]string, map[string][]engine.Fields) {
	t.Helper()
	events, err := s.Runs.Events(t.Context(), o.Principal(), o.Run, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	values := map[string][]engine.Fields{}
	for _, event := range events {
		var b struct{ Data engine.Fields }
		if err = json.Unmarshal(event.Body, &b); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, event.Kind)
		values[event.Kind] = append(values[event.Kind], b.Data)
	}
	return kinds, values
}

const ApprovalGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[{"variable":"text","type":"text-input","required":true}]}},
 {"id":"r","data":{"type":"human-input","title":"审核","form_content":"{{#s.text#}} {{#$output.note#}}",
 "delivery_methods":[{"type":"webapp"},{"type":"email","config":{"subject":"审核","body":"{{#s.text#}} {{#url#}}","debug_mode":true,"recipients":{"items":[{"type":"external","email":"a@example.org"},{"type":"external","email":"a@example.org"}]}}}],
 "inputs":[{"type":"paragraph","output_variable_name":"note","default":{"type":"variable","selector":["s","text"]}}],
 "user_actions":[{"id":"ok","title":"批准"}]}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"answer","value_selector":["r","__rendered_content"]}]}},
 {"id":"expired","data":{"type":"end","outputs":[{"variable":"state","value_selector":["r","__action_id"]}]}}
 ],"edges":[{"source":"s","target":"r"},{"source":"r","sourceHandle":"ok","target":"e"},{"source":"r","sourceHandle":"__timeout","target":"expired"}]}`
