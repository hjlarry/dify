package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func nativeShell() string {
	return strings.Replace(agentSoul, `"model":{`, `"env":{"variables":[{"key":"LANG","value":"en_US"},{"name":"TIMEOUT","default":5}],"secret_refs":[{"variable":"ACCESS","ref":"stored"},{"env_name":"DIRECT","value":"private-value"}]},
 "tools":{"cli_tools":[{"name":"demo","install_commands":["setup"],"setup_command":"prepare","env":{"variables":[{"name":"COLOR","value":"blue"}],"secret_refs":[{"name":"TOKEN","credential_id":"ref"}]}},
 {"name":"disabled","enabled":false},{"name":"unapproved","pre_authorized":false},{"name":"denied","permission":{"allowed":false}},
 {"name":"requires-review","dangerous":true},{"name":"bad","authorization_status":"denied"},{"name":"approved","risk_level":"dangerous","approved":true}]},
 "model":{`, 1)
}

func TestNativeAgentShell(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.s.Workflows.AgentShellEnabled = true
	received := make(chan run.AgentRunRequest, 1)
	h.backendRun(nativeShell(), func(w http.ResponseWriter, _ *http.Request, req run.AgentRunRequest) {
		received <- req
		agentEvent(w, "native", "1", "run_succeeded", "", obj{"output": "完成", "session_snapshot": obj{"schema_version": 2, "layers": obj{}}})
	})
	encrypted, err := h.s.Workflows.Providers.Vault.Encrypt(t.Context(), h.c.Tenant, provider.Credentials{"value": "private-cli-token"}, []string{"value"})
	if err != nil {
		t.Fatal(err)
	}
	var creds map[string]string
	if json.Unmarshal([]byte(encrypted), &creds) != nil || creds["value"] == "" || creds["value"] == "private-cli-token" {
		t.Fatal("unable to protect fixture")
	}
	h.exec(`UPDATE agents SET difyctl_pat_encrypted=$1 WHERE tenant_id=$2 AND app_id=$3`, creds["value"], h.c.Tenant, h.req.App)
	stream := h.stream(chatPath, chatBody())
	if len(stream) != 2 || stream[1]["event"] != "message_end" {
		t.Fatal(stream)
	}
	req := <-received
	shell := agentLayer(req, "shell")
	if shell["difyctl_token"] != "private-cli-token" || agentLayer(req, "runtime")["backend_binding_ref"] == nil || agentLayer(req, "runtime")["backend_binding_ref"] == "" || agentLayer(req, "read_media")["shell"] != "shell" {
		t.Fatal("missing runtime configuration")
	}
	cli := shell["cli_tools"].([]any)
	if len(cli) != 2 || cli[0].(obj)["name"] != "demo" || cli[1].(obj)["name"] != "approved" || len(cli[0].(obj)["install_commands"].([]any)) != 2 || len(cli[0].(obj)["secret_refs"].([]any)) != 1 {
		t.Fatal("unexpected tool grant")
	}
	env := shell["env"].([]any)
	if len(env) != 3 || env[0].(obj)["value"] != "en_US" || env[1].(obj)["value"] != "5" || env[2].(obj)["value"] != "private-value" || len(shell["secret_refs"].([]any)) != 1 {
		t.Fatal("invalid shell environment")
	}
	delete(shell, "difyctl_token")
	delete(shell, "env")
	data, _ := json.Marshal([]any{stream, req})
	if strings.Contains(string(data), "private-cli-token") || strings.Contains(string(data), "private-value") {
		t.Fatal("shell secrets escaped the shell layer")
	}
}
