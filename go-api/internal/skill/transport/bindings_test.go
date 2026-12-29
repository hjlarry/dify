package transport_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSkillBindings(t *testing.T) {
	c := setup(t)
	db := c.Storage.PG
	a, v := uuid.NewString(), uuid.NewString()
	endpoint := "workspaces/current/agents/" + a + "/skills"
	first := c.JSON("POST", skills, object{"name": "alpha", "display_name": "Live", "tags": []string{"T"}}, 201)["id"].(string)
	second := c.JSON("POST", skills, object{"name": "beta"}, 201)["id"].(string)
	version := c.JSON("POST", skills+"/"+first+"/publish", object{}, 200)
	ids := []string{second, first}
	in := object{"skill_ids": ids}
	c.JSON("PUT", endpoint, in, 404)
	pgtest.Exec(t, db, `INSERT INTO agents (id,tenant_id,name,description,role,scope,source,active_config_snapshot_id,active_config_is_published)
  VALUES($1,$2,'Worker','','','roster','roster',$3,true)`, a, c.Tenant, v)
	pgtest.Exec(t, db, `INSERT INTO agent_config_snapshots(id,agent_id,tenant_id,version,config_snapshot)
  VALUES($1,$2,$3,1,'{"config_skills":[{"name":"alpha","file_id":"old"}]}')`, v, a, c.Tenant)
	c.JSON("PUT", endpoint, object{"skill_ids": []string{first, first}}, 400)
	c.JSON("PUT", endpoint, object{"skill_ids": make([]string, 21)}, 400)
	c.JSON("PUT", endpoint, object{"skill_ids": []string{first, uuid.NewString()}}, 404)
	if out := c.JSON("PUT", endpoint, in, 400); out["code"] != "agent_skill_name_conflict" || out["details"].(object)["names"].([]any)[0] != "alpha" {
		t.Fatal(out)
	}
	check := func(want bool) {
		t.Helper()
		var published bool
		err := db.QueryRow(t.Context(), "SELECT active_config_is_published FROM agents WHERE id=$1", a).Scan(&published)
		if err != nil || published != want {
			t.Fatal(published, err)
		}
	}
	check(true)
	pgtest.Exec(t, db, `INSERT INTO agent_config_drafts(id,agent_id,tenant_id,draft_type,draft_owner_key,config_snapshot)
  VALUES($1,$2,$3,'draft','shared','{"config_skills":[{"name":"alpha","is_missing":true}]}')`, uuid.NewString(), a, c.Tenant)
	out := c.JSON("PUT", endpoint, in, 200)
	if len(out["data"].([]any)) != 0 || len(out["skill_ids"].([]any)) != 2 {
		t.Fatal(out)
	}
	check(false)
	rows := c.JSON("GET", endpoint, nil, 200)["data"].([]any)
	if len(rows) != 2 || rows[0].(object)["id"] != second || rows[0].(object)["status"] != "draft" || rows[1].(object)["status"] != "published" || rows[1].(object)["file_count"] != float64(1) {
		t.Fatal(rows)
	}
	c.JSON("PATCH", skills+"/"+first, object{"display_name": "Draft edit"}, 200)
	verify := func() {
		row := c.JSON("GET", endpoint, nil, 200)["data"].([]any)[1].(object)
		if row["status"] != "draft" || row["display_name"] != "Live" || row["priority"] != float64(1) || row["tags"].([]any)[0] != "T" {
			t.Fatal(row)
		}
	}
	verify()
	pgtest.Exec(t, db, `UPDATE skill_versions SET manifest='{"files":[]}' WHERE id=$1`, version["id"])
	verify()
	pgtest.Exec(t, db, "DELETE FROM agent_config_drafts WHERE agent_id=$1", a)
	c.JSON("PUT", endpoint, object{"skill_ids": []string{first}}, 200)
	c.JSON("PUT", endpoint, object{}, 200)
	if out = c.JSON("GET", endpoint, nil, 200); len(out["data"].([]any)) != 0 || len(out["skill_ids"].([]any)) != 0 {
		t.Fatal(out)
	}
}
