package conversation_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func nativeAssets(file, skill string) string {
	config := strings.Replace(nativeShell(), `"model":{`, `"config_skills":[{"name":"helper","description":"use it","file_id":"`+skill+`"}],"config_files":[{"name":"manual.txt","file_kind":"upload_file","file_id":"`+file+`","size":5},{"name":"removed","file_kind":"tool_file","is_missing":true}],"config_note":"ops","model":{`, 1)
	return strings.Replace(config, "private prompt", `[\u00a7skill:helper\u00a7] [\u00a7file:manual.txt\u00a7] [\u00a7skill:helper\u00a7] [\u00a7cli_tool:demo:old\u00a7]`, 1)
}

func TestNativeConfigLayer(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.s.Workflows.AgentShellEnabled = true
	file, skill := uuid.NewString(), uuid.NewString()
	soul := nativeAssets(file, skill)
	req := h.captureAgent(soul)
	cfg := agentLayer(req, "config")
	version := cfg["config_version"].(obj)
	if cfg["note"] != "ops" || cfg["agent_id"] != req.Metadata["agent_id"] || version["id"] != req.Metadata["agent_config_snapshot_id"] || version["writable"] != false || version["kind"] != "snapshot" {
		t.Fatal(cfg)
	}
	if len(cfg["skills"].([]any)) != 1 || len(cfg["files"].([]any)) != 1 || len(cfg["mentioned_skill_names"].([]any)) != 1 || cfg["mentioned_file_names"].([]any)[0] != "manual.txt" {
		t.Fatal(cfg)
	}
	if agentLayer(req, "agent_soul_prompt")["prefix"] != "helper manual.txt helper demo" {
		t.Fatal("unresolved prompt")
	}
	raw, _ := json.Marshal(cfg)
	for _, disallowed := range []string{file, skill, "removed", "private-value", "DIRECT", "ACCESS"} {
		if strings.Contains(string(raw), disallowed) {
			t.Fatal("unexpected asset reference")
		}
	}
	for _, bad := range []string{strings.Replace(soul, "manual.txt", "../bad", 1), strings.Replace(soul, "helper", "A zip", 1), strings.Replace(soul, skill, "", 1)} {
		if _, err := run.ParseAgentSoul(bad); err == nil {
			t.Fatal("invalid asset accepted")
		}
	}
}

func (h *host) configGet(path, tenant, version string, want int) obj {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), "GET", h.c.URL+"/inner/api/agent-config/"+path+"?config_version_kind=snapshot&tenant_id="+tenant+"&config_version_id="+version, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("X-Inner-Api-Key", "test-inner")
	res, err := h.c.Client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out obj
	if json.NewDecoder(res.Body).Decode(&out) != nil || res.StatusCode != want {
		h.t.Fatal(res.StatusCode, out)
	}
	return out
}
func (h *host) configFile() string {
	h.t.Helper()
	u, err := h.s.Workflows.Knowledge.Files.Save(h.t.Context(), knowledge.Scope{Tenant: h.c.Tenant, Account: h.c.Account}, knowledge.FileInput{Name: "source.txt", Media: "text/plain", Data: []byte("hello")}, false)
	if err != nil {
		h.t.Fatal(err)
	}
	return u.ID
}
func TestAgentConfigSnapshot(t *testing.T) {
	h := newHost(t, greeting)
	id := h.configFile()
	_, c := h.callbackTurn(nativeAssets(id, uuid.NewString()))
	prefix := c.Agent + "/"
	got := h.configGet(prefix+"manifest", c.Tenant, c.Snapshot, 200)
	if len(got["env_keys"].([]any)) != 2 || got["config_version"].(obj)["writable"] != false || got["files"].(obj)["items"].([]any)[0].(obj)["file_id"] != id {
		t.Fatal(got)
	}
	if v := h.configGet(prefix+"prompt", c.Tenant, c.Snapshot, 200); !strings.Contains(v["prompt"].(string), "skill:helper") {
		t.Fatal(v)
	}
	h.configGet(prefix+"manifest", uuid.NewString(), c.Snapshot, 404)
	h.configGet(prefix+"manifest", c.Tenant, uuid.NewString(), 404)
	cfg := obj{"kind": "file", "name": "manual.txt"}
	payload := obj{"tenant_id": c.Tenant, "config_version_kind": "snapshot", "config_version_id": c.Snapshot, "config": cfg}
	path := "agent-config/" + prefix + "download-request"
	h.inner(path, "", payload, 404)
	var result obj
	data := h.inner(path, "test-inner", payload, 200)
	if json.Unmarshal(data, &result) != nil || result["filename"] != "manual.txt" || result["size"] != float64(5) {
		t.Fatal(result)
	}
	resp := h.request("GET", result["download_uri"].(string), nil, 200)
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(b) != "hello" {
		t.Fatal("file content mismatch")
	}
	cfg["name"] = "removed"
	h.inner(path, "test-inner", payload, 409)
	cfg["name"] = "source.txt"
	h.inner(path, "test-inner", payload, 404)
	cfg["name"] = "../manual.txt"
	h.inner(path, "test-inner", payload, 400)
	cfg["name"] = "manual.txt"
	cfg["file_id"] = id
	h.inner(path, "test-inner", payload, 400)
}

func (h *host) skillZip(doc, extra string) string {
	h.t.Helper()
	var buffer bytes.Buffer
	z := zip.NewWriter(&buffer)
	for _, item := range []struct{ name, body string }{{"SKILL.md", doc}, {extra, "example"}} {
		part, err := z.Create(item.name)
		if err != nil {
			h.t.Fatal(err)
		}
		if _, err = io.WriteString(part, item.body); err != nil {
			h.t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		h.t.Fatal(err)
	}
	uri := h.fileRequest("upload", obj{"tenant_id": h.c.Tenant, "user_id": h.c.Account, "user_from": "account", "filename": "stored.zip", "mimetype": "application/zip", "max_size": buffer.Len()}, 200)["upload_uri"].(string)
	return h.sendFile(uri, "stored.zip", "application/zip", buffer.String(), 201)["id"].(string)
}
func TestAgentSkillInspection(t *testing.T) {
	h := newHost(t, greeting)
	doc := strings.Repeat("x", 66<<10)
	skill := h.skillZip(doc, "docs/guide.txt")
	_, c := h.callbackTurn(nativeAssets(h.configFile(), skill))
	get := func(want int) obj { return h.configGet(c.Agent+"/skills/helper/inspect", c.Tenant, c.Snapshot, want) }
	result := get(200)
	entries := result["files"].([]any)
	preview := result["skill_md"].(obj)
	if len(entries) != 3 || entries[1].(obj)["type"] != "directory" || entries[1].(obj)["path"] != "docs" || entries[2].(obj)["path"] != "docs/guide.txt" || preview["truncated"] != true || preview["size"] != float64(len(doc)) || preview["text"] != doc[:64<<10] {
		t.Fatal("incorrect listing or preview")
	}
	raw := h.inner("agent-config/"+c.Agent+"/download-request", "test-inner", obj{"tenant_id": c.Tenant, "config_version_id": c.Snapshot, "config_version_kind": "snapshot", "config": obj{"kind": "skill", "name": "helper"}}, 200)
	var d obj
	if json.Unmarshal(raw, &d) != nil || d["filename"] != "helper.zip" || !strings.Contains(d["download_uri"].(string), "as_attachment=true") {
		t.Fatal("wrong download")
	}
	for _, tc := range []struct {
		body, extra string
		status      int
	}{{"a", "../outside", 400}, {"\x00", "readme", 500}, {"a", "SKILL.md", 500}, {strings.Repeat("a", 1<<20+1), "notes", 500}} {
		config := nativeAssets(uuid.NewString(), h.skillZip(tc.body, tc.extra))
		h.exec(`UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE id=$1`, c.Snapshot, config)
		get(tc.status)
	}
}

func TestTemporarySkillDownload(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.connectAgent(nil)
	archive := h.skillZip("captured", "docs/ref")
	updated := h.skillZip("new", "docs/changed")
	c := h.temporaryClient(nativeAssets(uuid.NewString(), archive))
	w, _, auth := c.prepareChild(true)
	const endpoint = "agent-call/temporary-skill-download"
	auth["name"] = "helper"
	h.inner(endpoint, "test-inner", auth, 404)
	c.bindChild(w, auth)
	h.exec("UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE id=$1", c.owner.Config.Snapshot, nativeAssets(uuid.NewString(), updated))
	h.inner(endpoint, "wrong", auth, 404)
	auth["archive_id"] = updated
	h.inner(endpoint, "test-inner", auth, 400)
	delete(auth, "archive_id")
	auth["name"] = "other"
	h.inner(endpoint, "test-inner", auth, 404)
	auth["name"] = "../helper"
	h.inner(endpoint, "test-inner", auth, 400)
	auth["name"] = "helper"
	auth["dispatch_token"] = uuid.NewString()
	h.inner(endpoint, "test-inner", auth, 404)
	auth["dispatch_token"] = w.Token
	var receipt obj
	if err := json.Unmarshal(h.inner(endpoint, "test-inner", auth, 200), &receipt); err != nil {
		t.Fatal(err)
	}
	uri := receipt["download_uri"].(string)
	if receipt["filename"] != "helper.zip" || receipt["mime_type"] != "application/zip" || !strings.Contains(uri, archive) {
		t.Fatal("wrong archive")
	}
	response := h.request("GET", uri, nil, 200)
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	if err != nil || int(receipt["size"].(float64)) != len(data) {
		t.Fatal(err)
	}
	if err := h.s.Workflows.Runs.StopCall(t.Context(), w.Parent, w.ID, "parent_stopped"); err != nil {
		t.Fatal(err)
	}
	h.inner(endpoint, "test-inner", auth, 404)
}
