package conversation_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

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
