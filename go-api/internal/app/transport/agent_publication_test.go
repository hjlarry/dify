package transport_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const configuredAgent = `{"model":{"model_provider":"provider","model":"chat","plugin_id":"plugin"}}`

func TestAgentRosterPublication(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	agent := f.call("POST", "/agent", `{"name":"Edit"}`, 201)["id"].(string)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, Agent: agent}
	path := "/agent/" + agent
	pub := path + "/publish"
	draft := path + "/composer"
	before, err := f.store.PrepareAgentRelease(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if before.Draft != "" || before.Version == "" {
		t.Fatal(before)
	}
	if got := f.call("POST", pub, "{}", 400); got["code"] != "agent_model_not_configured" {
		t.Fatal(got)
	}
	saved := f.call("PUT", draft, composerBody(configuredAgent), 200)
	if _, err = f.store.PublishAgent(ctx, sc, before, nil); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatalf("stale active snapshot: %v", err)
	}
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, query, args...) }
	before, err = f.store.PrepareAgentRelease(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE agent_config_drafts SET home_snapshot_id=gen_random_uuid() WHERE id=$1`, before.Draft)
	if _, err = f.store.PublishAgent(ctx, sc, before, nil); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatalf("stale home: %v", err)
	}
	if v := f.call("POST", pub, "{}", 400); v["message"] != "The Agent draft Home snapshot is unavailable." {
		t.Fatal(v)
	}
	exec(`UPDATE agent_config_drafts SET home_snapshot_id=NULL,config_snapshot=config_snapshot||' ' WHERE id=$1`, before.Draft)
	if _, err = f.store.PublishAgent(ctx, sc, before, nil); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatalf("same draft id edited: %v", err)
	}
	skill := uuid.NewString()
	exec(`INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,0)`, f.tenant, agent, skill)
	first := f.call("POST", pub, `{"version_note":"first release"}`, 200)
	id := first["active_config_snapshot_id"].(string)
	snapshot := first["active_config_snapshot"].(map[string]any)
	shared := first["draft"].(map[string]any)
	if first["publication_kind"] != "first" || first["result"] != "success" || snapshot["id"] != id || snapshot["version"] != float64(2) || snapshot["version_note"] != "first release" || len(snapshot) != 5 || shared["id"] != before.Draft || shared["base_snapshot_id"] != id {
		t.Fatal(first)
	}
	if actual := f.call("GET", draft, "", 200); actual["config_revision"] != saved["config_revision"] || actual["active_config_is_published"] != true {
		t.Fatal(actual)
	}
	check := func(enabled bool) {
		t.Helper()
		var site, api bool
		if err := f.db.QueryRow(ctx, "SELECT enable_site,enable_api FROM apps WHERE id=$1", before.App).Scan(&site, &api); err != nil || site != enabled || api != enabled {
			t.Fatalf("site=%t api=%t %v", site, api, err)
		}
	}
	check(true)
	exec(`DELETE FROM agent_skill_bindings WHERE agent_id=$1`, agent)
	exec(`UPDATE apps SET enable_site=false,enable_api=false WHERE id=$1`, before.App)
	second := f.call("POST", pub, `{"version_note":null}`, 200)
	if second["publication_kind"] != "update" || second["active_config_snapshot"].(map[string]any)["version_note"] != nil {
		t.Fatal(second)
	}
	check(false)
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM agent_skill_binding_snapshots WHERE agent_id=$1 AND config_snapshot_id=$2 AND skill_id=$3 AND created_by=$4`, agent, id, skill, f.account).Scan(&count); err != nil || count != 1 {
		t.Fatalf("immutable skills=%d %v", count, err)
	}
	versions := f.call("GET", path+"/versions", "", 200)["data"].([]any)
	if len(versions) != 2 || versions[1].(map[string]any)["display_version"] != float64(1) {
		t.Fatal(versions)
	}
}

func TestAgentRosterPublicationBindingRollback(t *testing.T) {
	f := setup(t)
	agent := f.call("POST", "/agent", `{"name":"Owner"}`, 201)["id"].(string)
	path := "/agent/" + agent
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, s, args...) }
	space := uuid.NewString()
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
 VALUES ($1,$2,$3,'binding',gen_random_uuid(),'active')`, space, f.tenant, f.account)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id) VALUES ($1,$2)`, f.tenant, space)
	soul := configuredAgent[:len(configuredAgent)-1] + `,"knowledge":{"spaces":[{"name":"docs","id":"a","control_space_id":"` + space + `"}]}}`
	f.call("PUT", path+"/composer", composerBody(soul), 200)
	exec(`UPDATE agent_config_drafts SET home_snapshot_id=gen_random_uuid() WHERE agent_id=$1`, agent)
	check := func(epoch, active, versions int) {
		t.Helper()
		var matches bool
		if err := f.db.QueryRow(t.Context(), `SELECT external_access_epoch=$3
 AND (SELECT count(*) FROM app_knowledge_fs_space_joins WHERE control_space_id=$1 AND status='active')=$4
 AND (SELECT count(*) FROM agent_config_snapshots WHERE agent_id=$2)=$5
 FROM knowledge_fs_authorization_revisions WHERE control_space_id=$1`, space, agent, epoch, active, versions).Scan(&matches); err != nil || !matches {
			t.Fatalf("epoch=%d active=%d versions=%d: %v", epoch, active, versions, err)
		}
	}
	f.call("POST", path+"/publish", "{}", 400)
	check(0, 0, 1)
	exec(`UPDATE agent_config_drafts SET home_snapshot_id=NULL WHERE agent_id=$1`, agent)
	f.call("POST", path+"/publish", "{}", 200)
	check(1, 1, 2)
	f.call("PUT", path+"/composer", composerBody(configuredAgent), 200)
	check(1, 1, 2)
	f.call("POST", path+"/publish", "{}", 200)
	check(2, 0, 3)
}
