package transport_test

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func readExportedAgent(t *testing.T, b []byte) (domain.AgentDocument, map[string]string) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(body)
	}
	var doc domain.AgentDocument
	if err = dsl.Decode([]byte(files["app.yaml"]), &doc); err != nil {
		t.Fatal(err)
	}
	if _, err = doc.Package(); err != nil || !strings.Contains(files["manifest.yaml"], "dify.roster-agent") {
		t.Fatal(files, err)
	}
	return doc, files
}

func TestAgentAppExport(t *testing.T) {
	f := setup(t)
	item := f.call("POST", "/agent", `{"name":"Alpha 42","role":"Writer"}`, 201)
	agent, app := item["id"].(string), item["app_id"].(string)
	path := "/apps/" + app + "/export"
	editor := "/agent/" + agent
	f.call("PUT", editor+"/composer", composerBody(configuredAgent), 200)
	version := f.call("POST", editor+"/publish", "{}", 200)["active_config_snapshot_id"].(string)
	upload := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES($1,$2,'local','private/data','instructions.txt',5,'txt',$3)`, upload, f.tenant, f.account)
	cfg := `{"config_files":[{"file_kind":"upload_file","name":"instructions.txt","file_id":"` + upload + `"}],
 "model":{"model_provider":"draft","model":"chat","plugin_id":"acme/draft","credential_ref":{"id":"never-export-local-credential","type":"model","provider":"draft"}}}`
	pgtest.Exec(t, f.db, "UPDATE agent_config_drafts SET config_snapshot=$1 WHERE agent_id=$2 AND draft_type='draft'", cfg, agent)
	yaml := f.call("GET", path+"?format=yaml&include_secret=yes", "", 200)["data"].(string)
	if !strings.Contains(yaml, "instructions.txt") || strings.Contains(yaml, upload) || strings.Contains(yaml, "never-export-local-credential") || !strings.Contains(yaml, "is_missing: true") {
		t.Fatal(yaml)
	}
	old := f.call("GET", path+"?format=yaml&version_id="+version, "", 200)["data"].(string)
	if strings.Contains(old, "instructions.txt") || !strings.Contains(old, "model_provider: provider") {
		t.Fatal(old)
	}
	for _, q := range []string{"version_id=", "version_id=bad", "version_id=" + version + "&workflow_id=", "format=zip", "include_secret=bad"} {
		f.call("GET", path+"?"+q, "", 422)
	}
	f.call("GET", path+"?version_id="+uuid.NewString(), "", 404)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	checkClean := func() {
		t.Helper()
		// Content-Length lets the client finish reading before the handler's
		// deferred archive close runs. Allow that handler to return.
		deadline := time.Now().Add(2 * time.Second)
		for {
			files, err := os.ReadDir(temp)
			if err != nil {
				t.Fatal(err)
			}
			if len(files) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("temporary export still present: %v", files)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if body := f.call("GET", path, "", 500); body["code"] != "roster_agent_package_export_failed" || strings.Contains(body["message"].(string), "private/data") {
		t.Fatal(body)
	}
	checkClean()
	if err := f.store.Objects.Create(t.Context(), "private/data", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	get := func(q string) map[string]string {
		t.Helper()
		status, b, err := f.send("GET", path+q, "")
		if status != 200 || err != nil {
			t.Fatal(status, string(b), err)
		}
		doc, files := readExportedAgent(t, b)
		if doc.App["name"] != "Alpha 42" || doc.Packages["agent_1"].Metadata["role"] != "Writer" || strings.Contains(string(b), "private/data") || strings.Contains(string(b), "never-export-local-credential") || strings.Contains(string(b), upload) {
			t.Fatal(doc)
		}
		checkClean()
		return files
	}
	if files := get("?include_secret=true"); len(files) != 3 || files["f_000001.txt"] != "hello" {
		t.Fatal(files)
	}
	if files := get("?format=ifpkg&version_id=" + version); len(files) != 2 {
		t.Fatal(files)
	}
	f.apps.PackageLimits.Bytes = 140
	if body := f.call("GET", path, "", 413); body["code"] != "roster_agent_package_too_large" {
		t.Fatal(body)
	}
	checkClean()
	f.auth.Config.Edition = "CLOUD"
	f.auth.SaaS = agentPlan{plan: "sandbox"}
	f.call("POST", "/login", `{"email":"owner@example.test","password":"`+base64.StdEncoding.EncodeToString([]byte("Pass123456!"))+`"}`, 200)
	f.call("GET", path+"?version_id="+version, "", 403)
	f.call("GET", path+"?format=yaml", "", 200)
	f.auth.SaaS = agentPlan{plan: "team"}
	f.call("GET", path+"?format=yaml&version_id="+version, "", 200)
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	f.call("GET", path, "", 403)
	if access.kind != "agent" || access.id != agent || access.scene != "agent_import_export_dsl" {
		t.Fatal(access)
	}
}
