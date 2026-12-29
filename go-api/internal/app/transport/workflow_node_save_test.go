package transport_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func nodeSaveRequest(t *testing.T, raw string) domain.AgentComposer {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	c, err := domain.ParseAgentComposer(body, true)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWorkflowComposerNodeSave(t *testing.T) {
	f := setup(t)
	app, _, path := nodeEditor(t, f)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
	save := func(c domain.AgentComposer) (domain.View, error) {
		return f.store.SaveNodeJob(t.Context(), sc, "writer", c, domain.Filter{Unrestricted: true})
	}
	initial := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","node_job":{"workflow_prompt":"hello"},"agent_soul":{"config_note":"initial"}}`)
	out, err := save(initial)
	if err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any { t.Helper(); return f.call("GET", path, "", 200) }
	first := read()
	if first["config_revision"] != out["config_revision"] || first["hidden_app_backed"] != true || first["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(first)
	}
	id := first["agent"].(map[string]any)["id"].(string)
	version := first["active_config_snapshot"].(map[string]any)["id"].(string)
	pgtest.Exec(t, f.db, `INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot,base_snapshot_id) VALUES(gen_random_uuid(),$1,$2,'draft','',$3,$4)`, f.tenant, id, `{"config_files":[{"name":"ref","file_kind":"upload_file","is_missing":true}]}`, version)
	done := make(chan error, 2)
	for _, note := range []string{"editor one", "editor two"} {
		c := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","expected_config_revision":"`+first["config_revision"].(string)+`","agent_soul":{"config_note":"`+note+`"}}`)
		go func() { _, err := save(c); done <- err }()
	}
	ok, conflicts := 0, 0
	for range 2 {
		if err := <-done; err == nil {
			ok++
		} else if errors.Is(err, domain.ErrAgentChanged) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatal(ok, conflicts)
	}
	second := read()
	soul := second["agent_soul"].(map[string]any)
	if soul["config_note"] == "initial" || len(soul["config_files"].([]any)) != 1 || second["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(second)
	}
	child := f.call("POST", "/agent", `{"name":"Child"}`, 201)["id"].(string)
	previewTarget(t, f, child)
	add := `{"variant":"workflow","save_strategy":"add_call_agent","candidate_agent_id":"` + child + `","candidate_kind":"dify","expected_config_revision":"` + second["config_revision"].(string) + `","idempotency_key":"add-child"}`
	if _, err := f.store.SaveNodeJob(t.Context(), sc, "writer", nodeSaveRequest(t, add), domain.Filter{}); !errors.Is(err, domain.ErrCallTarget) {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := save(nodeSaveRequest(t, add)); err != nil {
			t.Fatal(err)
		}
	}
	last := read()
	if len(last["agent_soul"].(map[string]any)["call_agents"].([]any)) != 1 || last["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(last)
	}
	var count int
	var rebased bool
	if err := f.db.QueryRow(t.Context(), `SELECT count(*),bool_or(d.base_snapshot_id=s.id AND s.id=a.active_config_snapshot_id AND d.config_snapshot::jsonb=s.config_snapshot::jsonb AND s.config_snapshot::jsonb#>>'{config_files,0,name}'='ref')
 FROM agents a JOIN agent_config_snapshots s ON a.id=s.agent_id JOIN agent_config_drafts d ON a.id=d.agent_id WHERE a.id=$1`, id).Scan(&count, &rebased); err != nil || count != 3 || !rebased {
		t.Fatal(count, rebased, err)
	}
}
