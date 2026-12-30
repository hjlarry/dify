package acceptance_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) mcpTool(token, tool string, args object) object {
	d.T.Helper()
	msg := object{"jsonrpc": "2.0", "id": "call-1", "method": "tools/call", "params": object{"name": tool, "arguments": args}}
	raw, headers := d.service(token, "POST", openPrefix+"/mcp", msg, 200, map[string]string{"MCP-Protocol-Version": "2025-06-18"})
	var reply struct {
		ID     string
		Result struct {
			IsError           bool
			Content           []struct{ Text string }
			StructuredContent object
		}
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.ID != "call-1" || headers.Get("X-Dify-Catalog") == "" || reply.Result.IsError || len(reply.Result.Content) != 1 {
		d.T.Fatalf("MCP %s %v %.320s", tool, err, raw)
	}
	var text object
	if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &text); err != nil || !reflect.DeepEqual(text, reply.Result.StructuredContent) {
		d.T.Fatalf("inconsistent MCP text and structured response for %s", tool)
	}
	return text
}
func (d *deployment) mcpOps(token string) []string {
	d.T.Helper()
	var names []string
	for offset := 0; ; offset += 20 {
		page := d.mcpTool(token, "dify_find", object{"offset": offset})
		for _, op := range page["ops"].([]any) {
			names = append(names, op.(object)["op"].(string))
		}
		if page["next_offset"] == nil {
			if !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) || page["total"] != float64(len(names)) {
				d.T.Fatal("inconsistent MCP pages")
			}
			return names
		}
		if page["next_offset"] != float64(offset+20) || len(names) != offset+20 || offset > 1000 {
			d.T.Fatal("invalid MCP offset")
		}
	}
}

func TestOpenMCPJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	// The release lists 156 general and 149 personal operations. Four
	// completion-app settings are outside the retained product surface.
	for token, count := range map[string]int{"": 152, "sk-": 12, "dpat_": 145, "dfoa_": 152, "dfok_": 152, "dfoe_": 15} {
		names := d.mcpOps(token)
		for _, op := range []string{"ls", "tree", "grep", "find", "diff", "cat", "stat"} {
			if slices.Contains(names, "knowledge_fs."+op) != (token != "sk-" && token != "dfoe_") {
				t.Errorf("unexpected knowledge_fs.%s visibility for %q", op, token)
			}
		}
		if len(names) != count || slices.Contains(names, "switch.workspace") || slices.Contains(names, "run.console_app.chat") {
			t.Errorf("visible to %q = %d", token, len(names))
		}
	}
	read := d.openGrant("openapi:read", d.Tenant)
	write := d.settingsToken()
	call := func(token, tool, op string, input object) object {
		t.Helper()
		return d.mcpTool(token, "dify_"+tool, object{"op": op, "input": input})
	}
	dataset := call(write, "write", "create.dataset", object{"workspace_id": d.Tenant, "name": "MCP library", "indexing_technique": "economy"})
	target := object{"dataset_id": dataset["id"], "workspace_id": d.Tenant}
	if got := call(read, "read", "describe.dataset", target); got["name"] != "MCP library" {
		t.Fatal(got)
	}
	if got := call(write, "destructive", "delete.dataset", target); got["result"] != "success" {
		t.Fatal(got)
	}
	if got := call(read, "read", "get.dataset", object{"workspace_id": d.Tenant}); got["total"] != float64(0) {
		t.Fatal(got)
	}
	row := d.JSON("POST", "workspaces/current/skills", object{"name": "mcp-export"}, 201)
	file := call(read, "read", "export.skill", object{"workspace_id": d.Tenant, "skill_id": row["id"]})["file"].(object)
	data, _ := d.service("", "GET", strings.TrimPrefix(file["download_url"].(string), d.URL), nil, 200)
	if !strings.HasPrefix(string(data), "PK") || float64(len(data)) != file["size"] {
		t.Fatal("invalid ZIP transfer")
	}
	d.openModel()
	app, _ := d.publish(graphLLM)
	_, pat := d.personal(app)
	start := object{"app_id": app, "wait_seconds": 0, "idempotency_key": "mcp-start"}
	job := call(pat, "write", "run.console_app.workflow", start)
	wait := object{"app_id": app, "job_id": job["id"]}
	result := call(pat, "read", "wait.job", wait)
	if result["status"] != "succeeded" || result["outputs"].(object)["answer"] != "hello world" {
		t.Fatal(result)
	}
	stop()
	d.start("api")
	retry := call(pat, "write", "run.console_app.workflow", start)
	if retry["id"] != job["id"] || retry["run_id"] != job["run_id"] {
		t.Fatal("repeated MCP job")
	}
}
