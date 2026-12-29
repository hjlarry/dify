package acceptance_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentBoundSkill(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=local-key")
	d.start("api")
	d.Login()
	const skills = "workspaces/current/skills"
	row := d.JSON("POST", skills, object{"name": "bound-helper"}, 201)
	id := row["id"].(string)
	agent, ver := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Worker','','','roster','roster',$3)`, agent, d.Tenant, ver)
	cfg := `{"model":{"model_provider":"provider","model":"chat","plugin_id":"plugin"},"config_note":"Ready"}`
	pgtest.Exec(t, db, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,$4)`, ver, d.Tenant, agent, cfg)
	pgtest.Exec(t, db, `INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,$4,0)`, d.Tenant, agent, ver, id)
	base := "/inner/api/agent-config/" + agent + "/"
	q := "?tenant_id=" + d.Tenant + "&config_version_kind=snapshot&config_version_id=" + ver
	request := func(method, path string, body any, code int) object {
		t.Helper()
		raw, _ := d.service("", method, base+path, body, code, map[string]string{"X-Inner-Api-Key": "local-key"})
		var o object
		if err := json.Unmarshal(raw, &o); err != nil {
			t.Fatal(err, string(raw))
		}
		return o
	}
	items := func() []any { return request("GET", "manifest"+q, nil, 200)["skills"].(object)["items"].([]any) }
	if len(items()) != 0 {
		t.Fatal("draft visible to runtime")
	}
	d.JSON("POST", skills+"/"+id+"/publish", object{}, 200)
	list := items()
	if len(list) != 1 {
		t.Fatal(list)
	}
	asset := list[0].(object)
	if len(asset) != 7 || asset["id"] != id || asset["name"] != "bound-helper" || asset["file_id"] == nil || asset["hash"] == nil || asset["mime_type"] != "application/zip" {
		t.Fatal(asset)
	}
	inspect := "skills/bound-helper/inspect" + q
	got := request("GET", inspect, nil, 200)
	if got["id"] != id || got["file_id"] != asset["file_id"] || !strings.Contains(got["skill_md"].(object)["text"].(string), "bound-helper") {
		t.Fatal(got)
	}
	payload := object{"tenant_id": d.Tenant, "config_version_kind": "snapshot", "config_version_id": ver, "config": object{"kind": "skill", "name": "bound-helper"}}
	download := request("POST", "download-request", payload, 200)
	zip, _ := d.service("", "GET", strings.TrimPrefix(download["download_uri"].(string), d.URL), nil, 200)
	if !bytes.HasPrefix(zip, []byte("PK")) || download["filename"] != "bound-helper.zip" || float64(len(zip)) != asset["size"] {
		t.Fatal(download, asset)
	}
	request("GET", strings.Replace(inspect, d.Tenant, uuid.NewString(), 1), nil, 404)
	pgtest.Exec(t, db, `UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE id=$1`, ver, strings.TrimSuffix(cfg, "}")+`,"config_skills":[{"name":"bound-helper","is_missing":true}]}`)
	if local := items()[0].(object); local["is_missing"] != true || local["id"] != "bound-helper" {
		t.Fatal(local)
	}
	request("GET", inspect, nil, 409)
	request("POST", "download-request", payload, 409)
	pgtest.Exec(t, db, `UPDATE skill_versions SET manifest='{"name":"renamed","display_name":"更新","description":"Changed"}' WHERE skill_id=$1`, id)
	legacy := request("GET", "skills/renamed/inspect"+q, nil, 200)
	doc := legacy["skill_md"].(object)
	text := doc["text"].(string)
	if !strings.Contains(text, "name: renamed") || !strings.Contains(text, "description: Changed") || !strings.Contains(text, "display-name: 更新") || doc["size"] != float64(len(text)) {
		t.Fatal(doc)
	}
}
