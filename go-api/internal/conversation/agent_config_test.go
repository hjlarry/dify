package conversation_test

import (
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
	defer res.Body.Close()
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
	resp.Body.Close()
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
