package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPortableAgentSoul(t *testing.T) {
	raw := `{
  "model":{"plugin_id":"langgenius/openai","model_provider":"langgenius/openai/openai","model":"gpt-4","credential_ref":{"id":"private-model","type":"model","provider":"openai"}},
  "tools":{"dify_tools":[{"tool_name":"lookup","provider_type":"api","provider_id":"demo","credential_ref":{"id":"private-tool","type":"tool","provider":"demo"},"runtime_parameters":{"aPi_KeY":"private-key","SessionCredential":"private-cred","KeyFile_ID":"private-file","limit":12}}],
   "cli_tools":[{"name":"cli","env":{"secret_refs":[{"name":"secret-name","value":"private-value","key":"lookup","id":"private-id","permission":{"status":"private-status"}}]}}]},
  "human":{"contacts":[{"contact_id":"private-person","id":"private-contact","human_id":"private-human","tenant_id":"private-tenant","email":"test@example.org"}]},
  "env":{"secret_refs":[{"name":"name","env_name":"VAR","provider":"demo","provider_credential_id":"private-provider","credential_id":"private-secret"}]}}`
	got, err := PortableAgentSoul(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(got)
	if err != nil || strings.Contains(string(out), "private-") {
		t.Fatal("sensitive value retained", err)
	}
	if obj(got["model"])["credential_ref"] != nil || obj(entries(obj(got["human"])["contacts"])[0])["email"] != "test@example.org" {
		t.Fatal("model or contact incorrect")
	}
	tools := obj(got["tools"])
	tool := obj(entries(tools["dify_tools"])[0])
	params := obj(tool["runtime_parameters"])
	if tool["credential_type"] != "unauthorized" || tool["credential_ref"] != nil || len(params) != 4 || params["limit"] != float64(12) || params["aPi_KeY"] != nil {
		t.Fatal("tool was not portable")
	}
	cli := obj(entries(tools["cli_tools"])[0])
	if obj(entries(obj(cli["env"])["secret_refs"])[0])["key"] != "lookup" || obj(entries(obj(got["env"])["secret_refs"])[0])["provider"] != "demo" {
		t.Fatal("lost secret schema")
	}
	for _, broken := range []string{"", "null", `{"tools":42}`, `{"env":{"secret_refs":["id"]}}`} {
		if _, err := PortableAgentSoul(broken); err == nil {
			t.Fatal("accepted invalid Agent Soul")
		}
	}
}

func TestPortableToolSecrets(t *testing.T) {
	values := map[string]any{"a": []any{map[string]any{"DbPassword": "private", "secret_ref": "private", "refresh_TOKEN": "private", "weight": 1, "body": "unchanged"}}}
	clearToolSecrets(values)
	raw, _ := json.Marshal(values)
	if strings.Contains(string(raw), "private") || !strings.Contains(string(raw), "unchanged") {
		t.Fatal("nested parameter filtering")
	}
}
