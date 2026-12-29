package acceptance_test

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleAgentConfigEdits(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	id := d.JSON("POST", "agent", object{"name": "Attachments"}, 201)["id"].(string)
	root := "agent/" + id
	path := root + "/config/"
	get := func(url string) object { t.Helper(); return d.JSON("GET", url, nil, 200) }
	snapshot := get(path + "manifest")["config_version"].(object)["id"].(string)
	cfg := agentEditorSave(object{"allow_temporary_agents": true})
	cfg["expected_config_revision"] = "0"
	initial := d.JSON("PUT", root+"/composer", cfg, 200)
	rev := initial["config_revision"].(string)
	upload := func(name, text string) string {
		t.Helper()
		return d.consoleArchive("files/upload", name, []byte(text), 201)["id"].(string)
	}
	first, second, third := upload("page.txt", "old"), upload("also.txt", "another"), upload("page.txt", "new")
	row := object{"upload_file_id": first}
	if v := d.JSON("POST", path+"files?version_id="+snapshot, row, 403); v["code"] != "config_not_writable" {
		t.Fatal(v)
	}
	if v := d.JSON("POST", path+"files", row, 201); v["file"].(object)["file_id"] != first || v["config_version"].(object)["kind"] != "draft" {
		t.Fatal(v)
	}
	current := get(root + "/composer")["config_revision"].(string)
	if current == rev {
		t.Fatal("managed draft revision not advanced")
	}
	d.JSON("POST", path+"files", row, 201)
	if get(root + "/composer")["config_revision"] != current {
		t.Fatal("replaying attachment advanced revision")
	}
	cfg["expected_config_revision"] = rev
	d.JSON("PUT", root+"/composer", cfg, 409)
	batch := func(want int, ids ...string) object {
		t.Helper()
		return d.JSON("POST", path+"files/batch", object{"upload_file_ids": ids}, want)
	}
	batch(400)
	batch(400, "bad")
	foreign := upload("private.txt", "elsewhere")
	pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=gen_random_uuid() WHERE id=$1", foreign)
	if v := batch(404, third, second, foreign); v["code"] != "upload_file_not_found" {
		t.Fatal(v)
	}
	if rows := get(path + "files")["items"].([]any); len(rows) != 1 || rows[0].(object)["file_id"] != first {
		t.Fatal(rows)
	}
	files := batch(201, second, first, third)["files"].([]any)
	if len(files) != 2 || files[0].(object)["file_id"] != second || files[1].(object)["file_id"] != third || get(path + "files/page.txt/preview")["text"] != "new" {
		t.Fatal(files)
	}
	d.JSON("POST", root+"/build-draft/checkout", object{}, 200)
	d.JSON("POST", path+"files?draft_type=debug_build", row, 201)
	if get(path + "files/page.txt/preview?draft_type=debug_build")["text"] != "old" || get(path + "files/page.txt/preview")["text"] != "new" {
		t.Fatal("shared and personal attachments mixed")
	}

	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	part, err := z.Create("tree/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write([]byte("---\nname: helper\ndescription: A useful skill\n---\nRun.")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	d.consoleArchive(path+"skills/upload", "bad.zip", []byte("not a package"), 400)
	added := d.consoleArchive(path+"skills/upload", "upload.skill", archive.Bytes(), 201)
	if added["skill"].(object)["name"] != "helper" || added["skill"].(object)["file_id"] == nil {
		t.Fatal(added)
	}
	if get(path + "skills/helper/inspect")["description"] != "A useful skill" {
		t.Fatal(added)
	}
	for _, asset := range []string{"skills/helper", "files/page.txt"} {
		if v := d.JSON("DELETE", path+asset, nil, 200); v["result"] != "success" {
			t.Fatal(v)
		}
	}
	if len(get(path + "files")["items"].([]any)) != 1 || len(get(path + "skills")["items"].([]any)) != 0 || len(get(path + "files?draft_type=debug_build")["items"].([]any)) != 2 {
		t.Fatal("delete crossed draft scope")
	}
	app := d.JSON("POST", "apps", object{"name": "Node", "mode": "workflow"}, 201)["id"].(string)
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft',$4,'{}',$5,now())`, uuid.NewString(), d.Tenant, app, `{"nodes":[{"id":"writer","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}}],"edges":[]}`, d.Account)
	node := "apps/" + app + "/workflows/draft/nodes/writer/agent-composer"
	d.JSON("PUT", node, object{"variant": "workflow", "save_strategy": "node_job_only", "agent_soul": object{}}, 200)
	wf := "apps/" + app + "/agent/config/"
	query := "?node_id=writer"
	d.JSON("POST", wf+"files"+query, row, 201)
	d.JSON("POST", wf+"files/batch"+query, object{"upload_file_ids": []string{second, third}}, 201)
	if len(get(node)["agent_soul"].(object)["config_files"].([]any)) != 2 {
		t.Fatal("inline files not visible")
	}
	d.consoleArchive(wf+"skills/upload"+query, "test.zip", archive.Bytes(), 201)
	d.JSON("DELETE", wf+"skills/helper"+query, nil, 200)
	d.JSON("DELETE", wf+"files/page.txt"+query, nil, 200)
	if len(get(wf + "files" + query)["items"].([]any)) != 1 || len(get(wf + "skills" + query)["items"].([]any)) != 0 {
		t.Fatal("node assets unchanged")
	}
}
