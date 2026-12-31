package transport_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func packageWorkflow(t *testing.T, f *fixture) (string, string, string) {
	t.Helper()
	agent := f.call("POST", "/agent", `{"name":"Researcher"}`, 201)["id"].(string)
	root := "/agent/" + agent
	f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	f.call("POST", root+"/publish", "{}", 200)
	path := f.workflow("workflow")
	node := func(id string) string {
		return fmt.Sprintf(`{"id":%q,"data":{"type":"agent","agent_node_kind":"dify_agent","version":"2","title":%q,"agent_task":%q,"agent_binding":{"binding_type":"roster_agent","agent_id":%q}}}`, id, id, "Task "+id, agent)
	}
	graph := `{"nodes":[{"id":"start","data":{"type":"start"}},` + node("z") + "," + node("a") + `],"edges":[{"source":"start","target":"z"},{"source":"z","target":"a"}]}`
	f.call("POST", path+"/draft", `{"graph":`+graph+`,"features":{}}`, 200)
	f.call("POST", path+"/publish", "{}", 200)
	version := f.call("GET", path+"/publish", "", 200)["id"].(string)
	f.call("PUT", root+"/composer", composerBody(strings.Replace(configuredAgent, "chat", "later", 1)), 200)
	f.call("POST", root+"/publish", "{}", 200)
	return strings.TrimSuffix(path, "/workflows"), version, agent
}

func TestWorkflowAgentPackageExport(t *testing.T) {
	f := setup(t)
	root, version, agent := packageWorkflow(t, f)
	for _, q := range []string{"", "&workflow_id=" + version} {
		data := f.call("GET", root+"/export?format=yaml"+q, "", 200)["data"].(string)
		var doc domain.Document
		if err := dsl.Decode([]byte(data), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Agents) != 1 || strings.Contains(data, agent) || strings.Contains(data, "later") || !strings.Contains(data, "chat") {
			t.Fatal(data)
		}
		nodes := doc.Workflow.AgentNodes()
		if len(nodes) != 2 {
			t.Fatal(nodes)
		}
		for _, node := range nodes {
			b := node.Data["agent_binding"].(map[string]any)
			job := node.Data["agent_job"].(map[string]any)
			if b["binding_type"] != "roster_agent" || b["package_ref"] != "agent_1" || len(b) != 2 || job["workflow_prompt"] != "Task "+node.ID || job["session_generation"] == "" {
				t.Fatal(node)
			}
		}
	}
}

func TestWorkflowAgentPackageImport(t *testing.T) {
	f := setup(t)
	root, version, src := packageWorkflow(t, f)
	data := f.call("GET", root+"/export?format=yaml&workflow_id="+version, "", 200)["data"].(string)
	result := f.importDSL(data, "Copy", "", 200)
	if result["status"] != "completed" {
		t.Fatal(result)
	}
	app := result["app_id"].(string)
	check := func() string {
		t.Helper()
		var count, agents, snapshots, gens int
		var ids string
		if err := f.db.QueryRow(t.Context(), `SELECT count(*),count(distinct b.agent_id),count(distinct b.current_snapshot_id),
  count(distinct b.node_job_config::jsonb->>'session_generation'),string_agg(b.agent_id::text,',' ORDER BY b.node_id)
 FROM workflow_agent_node_bindings b
 JOIN agents a ON a.id=b.agent_id AND a.tenant_id=b.tenant_id AND a.app_id=b.app_id AND a.workflow_node_id=b.node_id
 JOIN agent_config_revisions r ON r.agent_id=a.id AND r.current_snapshot_id=b.current_snapshot_id
 WHERE b.app_id=$1 AND b.tenant_id=$2 AND b.workflow_version='draft' AND b.binding_type='inline_agent'
  AND a.scope='workflow_only' AND a.status='active' AND a.source='imported' AND r.operation='import_package'`, app, f.tenant).Scan(&count, &agents, &snapshots, &gens, &ids); err != nil || count != 2 || agents != 2 || snapshots != 2 || gens != 2 || strings.Contains(ids, src) {
			t.Fatal(count, agents, snapshots, gens, ids, err)
		}
		return ids
	}
	before := check()
	path := "/apps/" + app + "/workflows"
	draft := f.call("GET", path+"/draft", "", 200)
	for _, id := range []string{"a", "z"} {
		editor := f.call("GET", path+"/draft/nodes/"+id+"/agent-composer", "", 200)
		if job := editor["node_job"].(map[string]any); job["workflow_prompt"] != "Task "+id || strings.Contains(data, job["session_generation"].(string)) {
			t.Fatal(job)
		}
	}
	pgtest.Exec(t, f.db, `ALTER TABLE agents ADD CONSTRAINT fail_second CHECK (source!='imported' OR workflow_node_id!='a') NOT VALID`)
	f.importDSL(data, "Rejected", app, 503)
	if check() != before || f.call("GET", path+"/draft", "", 200)["hash"] != draft["hash"] {
		t.Fatal("failed overwrite changed draft")
	}
	pgtest.Exec(t, f.db, "ALTER TABLE agents DROP CONSTRAINT fail_second")
	if r := f.importDSL(data, "Updated", app, 200); r["app_id"] != app || check() == before {
		t.Fatal(r)
	}
	var active int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM agents WHERE app_id=$1 AND status='active' AND scope='workflow_only'`, app).Scan(&active); err != nil || active != 2 {
		t.Fatalf("left %d active Agents: %v", active, err)
	}
	f.call("POST", path+"/publish", "{}", 200)
	var portable domain.Document
	if err := dsl.Decode([]byte(data), &portable); err != nil {
		t.Fatal(err)
	}
	pkg := portable.Agents["agent_1"].(map[string]any)
	pkg["workspace_skills"] = []any{map[string]any{"name": "absent", "priority": 1}}
	pkg["omitted_assets"] = []any{map[string]any{"kind": "file", "name": "lost.txt"}}
	raw, err := dsl.Encode(portable)
	if err != nil {
		t.Fatal(err)
	}
	r := f.importDSL(string(raw), "Warnings", "", 200)
	w := r["warnings"].([]any)
	if r["status"] != "completed-with-warnings" || len(w) != 4 {
		t.Fatal(r)
	}
	for i, item := range w {
		if item.(map[string]any)["code"] != []string{"agent_file_omitted", "agent_workspace_skill_unresolved"}[i%2] {
			t.Fatal(w)
		}
	}
}

func workflowResources(t *testing.T, f *fixture) (string, []byte) {
	t.Helper()
	root, version, agent := packageWorkflow(t, f)
	app := strings.TrimPrefix(root, "/apps/")
	icon, file := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, q, args...) }
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by)
 VALUES($1,$2,'local','original/icon','logo.svg',4,'svg','image/svg+xml',$3),
 ($4,$2,'local','original/doc','manual.pdf',3,'pdf','application/pdf',$3)`, icon, f.tenant, f.account, file)
	exec(`UPDATE apps SET icon_type='image',icon=$2 WHERE id=$1`, app, icon)
	exec(`UPDATE agents SET icon_type='image',icon=$2 WHERE id=$1`, agent, icon)
	exec(`UPDATE agent_config_snapshots SET config_snapshot=$1 WHERE id IN(SELECT current_snapshot_id FROM workflow_agent_node_bindings WHERE app_id=$2 AND workflow_id=$3)`,
		`{"model":{"model_provider":"provider","model":"old","plugin_id":"plugin"},"config_files":[{"file_id":"`+file+`","file_kind":"upload_file","name":"manual.pdf"}]}`, app, version)
	for key, body := range map[string]string{"original/icon": "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"1\" height=\"1\"></svg>", "original/doc": "PDF"} {
		if err := f.store.Objects.Create(t.Context(), key, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	code, b, err := f.send("GET", root+"/export?workflow_id="+version, "")
	if code != 200 || err != nil {
		t.Fatal(code, string(b), err)
	}
	for _, private := range []string{icon, file, agent, "original/"} {
		if bytes.Contains(b, []byte(private)) {
			t.Fatal(private)
		}
	}
	return root, b
}

func TestWorkflowAgentPackageAssets(t *testing.T) {
	f := setup(t)
	_, b := workflowResources(t, f)
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, item := range z.File {
		r, err := item.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[item.Name] = string(data)
	}
	if len(files) != 4 || files["f_000001.pdf"] != "PDF" || !strings.Contains(files["i_000001.svg"], "<svg") || !strings.Contains(files["manifest.yaml"], "agent_resources") || !strings.Contains(files["app.yaml"], "manual.pdf") {
		t.Fatal(files)
	}
}

func futurePackage(t *testing.T, data []byte) []byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	items := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		items[f.Name], err = io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	app := items["app.yaml"]
	next := bytes.Replace(app, []byte("0.7.0"), []byte("0.8.0"), 1)
	if bytes.Equal(app, next) {
		t.Fatal("no version")
	}
	items["app.yaml"] = next
	hash := func(body []byte) []byte { return fmt.Appendf(nil, "%x", sha256.Sum256(body)) }
	items["manifest.yaml"] = bytes.ReplaceAll(items["manifest.yaml"], hash(app), hash(next))
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for path, b := range items {
		dst, err := w.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestWorkflowAgentPackageAssetRestore(t *testing.T) {
	f := setup(t)
	_, b := workflowResources(t, f)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	for _, key := range []string{"original/icon", "original/doc"} {
		if err := f.store.Objects.Remove(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	current := f.uploadPackage(b, "Now", 200)
	pending := f.uploadPackage(futurePackage(t, b), "Future", 202)
	if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	path := "/apps/imports/" + pending["id"].(string) + "/confirm"
	confirmed := f.call("POST", path, "{}", 200)
	f.call("POST", path, "{}", 400)
	for _, r := range []map[string]any{current, confirmed} {
		if r["status"] != "completed" || len(r["warnings"].([]any)) != 0 {
			t.Fatal(r)
		}
		app := r["app_id"].(string)
		var matched int
		if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM agents a JOIN apps p ON p.id=a.app_id AND p.tenant_id=a.tenant_id
 JOIN upload_files u ON u.tenant_id=a.tenant_id AND u.id::text=a.icon AND p.icon=a.icon
 JOIN agent_config_snapshots s ON s.agent_id=a.id AND s.id=a.active_config_snapshot_id
 JOIN upload_files d ON d.tenant_id=a.tenant_id AND d.id::text=s.config_snapshot::jsonb #>> '{config_files,0,file_id}'
 WHERE a.app_id=$1 AND u.key!='original/icon' AND d.key!='original/doc' AND d.used`, app).Scan(&matched); err != nil || matched != 2 {
			t.Fatal(matched, err)
		}
		code, again, err := f.send("GET", "/apps/"+app+"/export", "")
		if err != nil || code != 200 || bytes.Count(again, []byte("PDF")) != 2 || bytes.Count(again, []byte("<svg ")) != 1 {
			t.Fatal(code, len(again), err)
		}
	}
}

func TestWorkflowAgentAppCopy(t *testing.T) {
	f := setup(t)
	root, _, agent := packageWorkflow(t, f)
	// A roster-only copy retains shared identities. The portable DSL still
	// contains packages and imports independent inline Agents.
	shared := f.call("POST", root+"/copy", `{"name":"Shared"}`, 201)["id"].(string)
	count := func(app, kind string) int {
		t.Helper()
		var n int
		if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM workflow_agent_node_bindings WHERE app_id=$1 AND workflow_version='draft' AND binding_type=$2`, app, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(shared, "roster_agent") != 2 {
		t.Fatal("roster lost")
	}
	data := f.call("GET", root+"/export?format=yaml", "", 200)["data"].(string)
	mixed := f.importDSL(data, "Mixed", "", 200)["app_id"].(string)
	if count(mixed, "inline_agent") != 2 {
		t.Fatal("inline lost")
	}
	path := "/apps/" + mixed + "/workflows/draft"
	draft := f.call("GET", path, "", 200)
	graph := draft["graph"].(map[string]any)
	for _, v := range graph["nodes"].([]any) {
		node := v.(map[string]any)
		if node["id"] == "a" {
			d := node["data"].(map[string]any)
			d["agent_binding"] = map[string]any{"binding_type": "roster_agent", "agent_id": agent}
			d["continue_agent_session"] = false
		}
	}
	input, err := json.Marshal(map[string]any{"graph": graph, "features": map[string]any{}, "hash": draft["hash"]})
	if err != nil {
		t.Fatal(err)
	}
	f.call("POST", path, string(input), 200)
	if count(mixed, "inline_agent") != 1 || count(mixed, "roster_agent") != 1 {
		t.Fatal("mixed source")
	}
	dst := f.call("POST", "/apps/"+mixed+"/copy", `{"name":"Duplicate"}`, 201)["id"].(string)
	var ok bool
	err = f.db.QueryRow(t.Context(), `SELECT count(*)=2 AND bool_and(
 a.binding_type=b.binding_type AND a.node_job_config::jsonb-'session_generation'=b.node_job_config::jsonb-'session_generation'
 AND a.node_job_config::jsonb->>'session_generation' <> b.node_job_config::jsonb->>'session_generation'
 AND CASE WHEN a.node_id='a' THEN b.agent_id=$3 AND a.agent_id=b.agent_id
 ELSE a.agent_id<>b.agent_id AND a.current_snapshot_id<>b.current_snapshot_id END)
 FROM workflow_agent_node_bindings a JOIN workflow_agent_node_bindings b ON a.node_id=b.node_id
 WHERE a.app_id=$1 AND b.app_id=$2 AND a.workflow_version='draft' AND b.workflow_version='draft'`, mixed, dst, agent).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("binding identities, job or session mismatch", err)
	}
	f.call("POST", "/apps/"+dst+"/workflows/publish", "{}", 200)

	var crafted domain.Document
	if err := dsl.Decode([]byte(data), &crafted); err != nil {
		t.Fatal(err)
	}
	crafted.Workflow.AgentNodes()[0].Data["agent_binding"] = map[string]any{"binding_type": "roster_agent", "agent_id": agent}
	raw, err := dsl.Encode(crafted)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.importDSL("PreserveRoster: true\n"+string(raw), "External", "", 400); got["status"] != "failed" {
		t.Fatal(got)
	}
}
