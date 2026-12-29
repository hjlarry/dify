package acceptance_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleAgentConfigSelection(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	id := d.JSON("POST", "agent", object{"name": "Config"}, 201)["id"].(string)
	path := "agent/" + id
	get := func(url string, status int) object { t.Helper(); return d.JSON("GET", url, nil, status) }
	check := func(url, kind, note string) string {
		t.Helper()
		out := get(url, 200)
		ver := out["config_version"].(object)
		if ver["kind"] != kind || ver["writable"] != (kind != "snapshot") || out["note"] != note {
			t.Fatal(out)
		}
		return ver["id"].(string)
	}
	manifest := path + "/config/manifest"
	snapshot := check(manifest, "snapshot", "")
	if v := get(manifest+"?draft_type=debug_build", 404); v["code"] != "config_version_not_found" {
		t.Fatal(v)
	}
	get(manifest+"?draft_type=private", 400)
	get(manifest+"?version_id="+uuid.NewString(), 404)
	d.JSON("PUT", path+"/composer", agentEditorSave(object{"config_note": "shared"}), 200)
	shared := check(manifest, "draft", "shared")
	build := path + "/build-draft"
	personal := d.JSON("POST", build+"/checkout", object{}, 200)["draft"].(object)["id"]
	d.JSON("PUT", build, agentEditorSave(object{"config_note": "mine"}), 200)
	if check(manifest+"?draft_type=debug_build", "build_draft", "mine") != personal || check(manifest+"?version_id="+snapshot+"&draft_type=debug_build", "snapshot", "") != snapshot {
		t.Fatal("version changed")
	}
	get(manifest+"?version_id="+shared, 404)
	get(manifest+"?version_id="+personal.(string), 404)
	for _, kind := range []string{"files", "skills"} {
		out := get(path+"/config/"+kind, 200)
		if out["agent_id"] != id || out["config_version"].(object)["id"] != shared || len(out["items"].([]any)) != 0 {
			t.Fatal(out)
		}
	}
	app := d.JSON("POST", "apps", object{"mode": "workflow", "name": "Flow"}, 201)["id"].(string)
	w := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft',$4,'{}',$5,now())`, w, d.Tenant, app, `{"nodes":[{"id":"writer","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}}],"edges":[]}`, d.Account)
	node := "apps/" + app + "/workflows/draft/nodes/writer/agent-composer"
	files := "apps/" + app + "/agent/config/"
	if v := get(files+"manifest?node_id=writer", 400); v["code"] != "agent_not_bound" {
		t.Fatal(v)
	}
	state := d.JSON("PUT", node, object{"variant": "workflow", "save_strategy": "node_job_only", "agent_soul": object{"config_note": "node"}}, 200)
	who := state["agent"].(object)["id"].(string)
	live := check(files+"manifest?node_id=writer", "snapshot", "node")
	pgtest.Exec(t, db, `INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot,base_snapshot_id)
 VALUES(gen_random_uuid(),$1,$2,'draft','','{"config_note":"stale"}',gen_random_uuid())`, d.Tenant, who)
	if check(files+"manifest?node_id=writer", "snapshot", "node") != live {
		t.Fatal("stale draft selected")
	}
	pgtest.Exec(t, db, `UPDATE agent_config_drafts SET base_snapshot_id=$2 WHERE agent_id=$1`, who, live)
	check(files+"manifest?node_id=writer", "draft", "stale")
	get(files+"manifest?node_id=writer&version_id="+snapshot, 404)
	for _, kind := range []string{"files", "skills"} {
		out := get(files+kind+"?node_id=writer&version_id="+live, 200)
		if out["agent_id"] != who || out["config_version"].(object)["id"] != live {
			t.Fatal(out)
		}
	}
}
