package acceptance_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type configHost struct {
	*deployment
	agent, snapshot, shared, build string
}

func agentConfigHost(t *testing.T, config string) configHost {
	t.Helper()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=build-key")
	d.start("api")
	d.Login()
	h := configHost{d, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Writer','','','roster','roster',$3)`, h.agent, h.Tenant, h.snapshot)
	pgtest.Exec(t, db, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,'{"config_note":"release"}')`, h.snapshot, h.Tenant, h.agent)
	pgtest.Exec(t, db, `INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,account_id,config_snapshot) VALUES($1,$2,$3,'draft','shared',NULL,'{"config_note":"draft"}'),($4,$2,$3,'debug_build',$5::text,$5::text::uuid,$6)`, h.shared, h.Tenant, h.agent, h.build, h.Account, config)
	return h
}
func (h configHost) request(method, path string, input object, code int) object {
	h.T.Helper()
	b, _ := h.service("", method, "/inner/api/agent-config/"+h.agent+"/"+path, input, code, map[string]string{"X-Inner-Api-Key": "build-key"})
	var result object
	if err := json.Unmarshal(b, &result); err != nil {
		h.T.Fatal(err, string(b))
	}
	return result
}
func (h configHost) read(path, version, kind, user string, code int) object {
	h.T.Helper()
	return h.request("GET", path+"?tenant_id="+h.Tenant+"&config_version_kind="+kind+"&config_version_id="+version+"&user_id="+user, nil, code)
}
func TestAgentConfigDraftOwner(t *testing.T) {
	h := agentConfigHost(t, `{"config_note":"private","prompt":{"system_prompt":"原文"},"env":{"variables":[{"key":"TOKEN","value":"hidden"}]}}`)
	for kind, id := range map[string]string{"snapshot": h.snapshot, "draft": h.shared, "build_draft": h.build} {
		m := h.read("manifest", id, kind, h.Account, 200)
		ver := m["config_version"].(object)
		if ver["id"] != id || ver["kind"] != kind || ver["writable"] != (kind != "snapshot") || m["note"] != map[string]string{"snapshot": "release", "draft": "draft", "build_draft": "private"}[kind] {
			t.Fatal(m)
		}
	}
	if r := h.read("prompt", h.build, "build_draft", h.Account, 200); r["prompt"] != "原文" {
		t.Fatal(r)
	}
	if r := h.read("manifest", h.build, "build_draft", "", 400); r["code"] != "missing_user_id" {
		t.Fatal(r)
	}
	h.read("manifest", h.build, "build_draft", uuid.NewString(), 404)
	h.read("manifest", h.shared, "build_draft", h.Account, 404)
	h.read("manifest", h.build, "draft", h.Account, 404)
	h.read("manifest", h.snapshot, "draft", h.Account, 404)
	h.read("manifest", h.build, "snapshot", h.Account, 404)
	h.read("manifest", h.shared, "draft", "", 200)
}

func (h configHost) target() object {
	return object{"tenant_id": h.Tenant, "user_id": h.Account, "config_version_kind": "build_draft", "config_version_id": h.build}
}

func TestAgentConfigEdits(t *testing.T) {
	const ref = "[\u00a7agent:96205cf3-593f-4d77-bd82-7935ad148973:output\u00a7]"
	const other = "[\u00a7agent:unresolved:name\u00a7]"
	h := agentConfigHost(t, `{"prompt":{"system_prompt":"`+ref+other+`","custom":9007199254740993},"env":{"variables":[{"key":"TOKEN","value":"private"}]},"tools":{"dify_tools":[{"enabled":false}]}}`)
	body := h.target()
	h.request("PUT", "prompt", body, 400)
	body["prompt"] = nil
	h.request("PUT", "prompt", body, 400)
	for _, invalid := range []string{"", other, ref, other + ref, ref + other + other} {
		body["prompt"] = invalid
		if err := h.request("PUT", "prompt", body, 400); err["code"] != "builder_delegation_read_only" {
			t.Fatal(err)
		}
	}
	if r := h.read("prompt", h.build, "build_draft", h.Account, 200); r["prompt"] != ref+other {
		t.Fatal(r)
	}
	body = h.target()
	body["note"] = "hidden"
	body["user_id"] = uuid.NewString()
	h.request("PUT", "note", body, 404)
	body["user_id"] = h.Account
	for kind, id := range map[string]string{"snapshot": h.snapshot, "draft": h.shared} {
		body["config_version_kind"], body["config_version_id"] = kind, id
		if r := h.request("PUT", "note", body, 403); r["code"] != "config_not_writable" {
			t.Fatal(r)
		}
	}
	prompt := "你好\n" + ref + " text " + other + " [\u00a7agent:old:output\u00a7]"
	t.Run("concurrent", func(t *testing.T) {
		for key, value := range map[string]string{"prompt": prompt, "note": "Saved"} {
			t.Run(key, func(t *testing.T) {
				t.Parallel()
				d, c := *h.deployment, *h.Console
				c.T = t
				d.Console = &c
				host := h
				host.deployment = &d
				input := host.target()
				input[key] = value
				if result := host.request("PUT", key, input, 200); len(result) != 1 || result[key] != value {
					t.Fatal(result)
				}
			})
		}
	})
	if r := h.read("prompt", h.build, "build_draft", h.Account, 200); r["prompt"] != prompt {
		t.Fatal(r)
	}
	if r := h.read("manifest", h.build, "build_draft", h.Account, 200); r["note"] != "Saved" {
		t.Fatal(r)
	}
	var stored string
	if err := h.Storage.PG.QueryRow(t.Context(), "SELECT config_snapshot FROM agent_config_drafts WHERE id=$1", h.build).Scan(&stored); err != nil || !strings.Contains(stored, "9007199254740993") || !strings.Contains(stored, `"enabled":false`) || !strings.Contains(stored, "private") {
		t.Fatal("lost unrelated fields", err)
	}
	body = h.target()
	body["note"] = ""
	if r := h.request("PUT", "note", body, 200); r["note"] != "" {
		t.Fatal(r)
	}
}

func TestAgentConfigEnv(t *testing.T) {
	h := agentConfigHost(t, `{"env":{"variables":[{"key":"KEEP","value":"old"},{"name":"REMOVE","value":"gone"},{"variable":"UNTOUCHED","value":"original","extra":1}],"secret_refs":[{"key":"SPECIAL"}]}}`)
	body := h.target()
	for _, bad := range []string{"NEW=rollback\nMISSING", "=bad", "export 1KEY=bad", "D='abc", "KEY=\"attr\" tail"} {
		body["env_text"] = bad
		if result := h.request("PATCH", "env", body, 400); result["code"] != "invalid_env_file" {
			t.Fatal(result)
		}
	}
	body["env_text"] = "# comment\r\nexport KEEP=new-value # comment\nREMOVE=\nNEW='two words'\n中文=OK#1\nEMPTY=\"\"\nQUOTED=\"a\\nb\\t\\\"yes\\\"\" # end\nNOT_HOST=${HOME:-unset}\n"
	out := h.request("PATCH", "env", body, 200)
	raw, _ := json.Marshal(out)
	if string(raw) != `{"env_keys":["KEEP","UNTOUCHED","NEW","中文","EMPTY","QUOTED","NOT_HOST"]}` {
		t.Fatal(out)
	}
	var stored string
	if err := h.Storage.PG.QueryRow(t.Context(), "SELECT config_snapshot FROM agent_config_drafts WHERE id=$1", h.build).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Env struct {
			Variables []object
			Secrets   []object `json:"secret_refs"`
		}
	}
	if err := json.Unmarshal([]byte(stored), &cfg); err != nil || len(cfg.Env.Secrets) != 1 || len(cfg.Env.Variables) != 7 || cfg.Env.Variables[1]["extra"] != float64(1) {
		t.Fatal(err, cfg)
	}
	for i, want := range []string{"new-value", "original", "two words", "OK#1", "", "a\nb\t\"yes\"", "unset"} {
		if cfg.Env.Variables[i]["value"] != want {
			t.Fatal(i, cfg.Env.Variables[i])
		}
	}
	body["env_text"] = "KEEP=\nKEEP=last\nDROP=again\nDROP="
	if u := h.request("PATCH", "env", body, 200)["env_keys"].([]any); len(u) != 7 || u[0] != "KEEP" {
		t.Fatal(u)
	}
}

func TestAgentConfigPush(t *testing.T) {
	h := agentConfigHost(t, `{"config_note":"original","env":{"variables":[{"key":"OLD","value":"existing"}]}}`)
	const skills = "workspaces/current/skills"
	id := h.JSON("POST", skills, object{"name": "helper", "description": "Demo Skill"}, 201)["id"].(string)
	h.JSON("POST", skills+"/"+id+"/publish", object{}, 200)
	var file string
	db := h.Storage.PG
	if err := db.QueryRow(t.Context(), "SELECT archive_tool_file_id::text FROM skill_versions WHERE skill_id=$1", id).Scan(&file); err != nil {
		t.Fatal(err)
	}
	upload := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role,mime_type,hash)
 VALUES ($1,$2,'local','upload/key','note.txt',123,'txt',$3,'account','text/plain','content-hash')`, upload, h.Tenant, h.Account)
	count := func(want int) {
		t.Helper()
		var rows int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM tool_files WHERE tenant_id=$1", h.Tenant).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		paths, err := filepath.Glob(filepath.Join(h.dir, "storage", "tools", h.Tenant, "*"))
		if err != nil || len(paths) != want || rows != want {
			t.Fatalf("tool files %d stored %d want %d %v", rows, len(paths), want, err)
		}
	}
	count(1)
	body := h.target()
	source := object{"kind": "tool_file", "id": file}
	useSkill := object{"name": "helper", "file_ref": source}
	useUpload := object{"name": "guide.txt", "file_ref": object{"kind": "upload_file", "id": upload}}
	body["files"] = []object{useUpload, {"name": "package.zip", "file_ref": source}}
	body["skills"] = []object{useSkill}
	body["env_text"] = "BAD"
	body["note"] = "saved"
	if result := h.request("POST", "push", body, 400); result["code"] != "invalid_env_file" {
		t.Fatal(result)
	}
	count(1)
	original := h.read("manifest", h.build, "build_draft", h.Account, 200)
	if original["note"] != "original" || len(original["files"].(object)["items"].([]any)) != 0 || len(original["skills"].(object)["items"].([]any)) != 0 {
		t.Fatal(original)
	}
	body["env_text"] = "OLD=\nNEW=value"
	foreign := uuid.NewString()
	pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=$2 WHERE id=$1", upload, foreign)
	if r := h.request("POST", "push", body, 404); r["code"] != "source_not_found" {
		t.Fatal(r)
	}
	count(1)
	pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=$2 WHERE id=$1", upload, h.Tenant)
	body["skills"] = []object{{"name": "bad", "file_ref": source}}
	if r := h.request("POST", "push", body, 400); r["code"] != "skill_name_mismatch" {
		t.Fatal(r)
	}
	body["skills"] = []object{{"name": "helper", "file_ref": useUpload["file_ref"]}}
	if r := h.request("POST", "push", body, 400); r["code"] != "invalid_skill_file_ref" {
		t.Fatal(r)
	}
	count(1)
	body["skills"] = []object{useSkill, useSkill}
	result := h.request("POST", "push", body, 200)
	files := result["files"].(object)["items"].([]any)
	items := result["skills"].(object)["items"].([]any)
	if result["note"] != "saved" || result["env_keys"].([]any)[0] != "NEW" || len(files) != 2 || files[0].(object)["hash"] != "content-hash" || files[1].(object)["file_id"] != file || len(items) != 1 {
		t.Fatal(result)
	}
	saved := items[0].(object)
	if saved["name"] != "helper" || saved["file_id"] == file || saved["description"] != "Demo Skill" {
		t.Fatal(saved)
	}
	count(2)
	get := h.target()
	get["config"] = object{"kind": "skill", "name": "helper"}
	download := h.request("POST", "download-request", get, 200)
	raw, _ := h.service("", "GET", strings.TrimPrefix(download["download_uri"].(string), h.URL), nil, 200)
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != saved["hash"] {
		t.Fatal(saved)
	}
	body = h.target()
	body["files"] = []object{{"name": "guide.txt"}}
	body["skills"] = []object{{"name": "helper", "file_ref": nil}}
	result = h.request("POST", "push", body, 200)
	if len(result["files"].(object)["items"].([]any)) != 1 || len(result["skills"].(object)["items"].([]any)) != 0 {
		t.Fatal(result)
	}
	h.request("POST", "download-request", get, 404)
	count(2)
}
