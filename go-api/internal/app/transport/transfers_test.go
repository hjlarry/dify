package transport_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/workflow"
)

func (f *fixture) importDSL(yaml, name, target string, want int) map[string]any {
	f.t.Helper()
	b, _ := json.Marshal(map[string]string{"mode": "yaml-content", "yaml_content": yaml, "name": name, "app_id": target})
	return f.call("POST", "/apps/imports", string(b), want)
}

func (f *fixture) uploadPackage(data []byte, name string, want int) map[string]any {
	f.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("name", name)
	file, err := mw.CreateFormFile("file", "App.ifpkg")
	if err != nil {
		f.t.Fatal(err)
	}
	_, _ = file.Write(data)
	_ = mw.Close()
	req, err := http.NewRequestWithContext(f.t.Context(), "POST", f.base+"/console/api/apps/imports", &body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for _, c := range f.client.Jar.Cookies(req.URL) {
		if c.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", c.Value)
		}
	}
	res, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		f.t.Fatalf("upload %d want %d %s %v", res.StatusCode, want, b, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		f.t.Fatal(err)
	}
	return doc
}

func TestAppDSLAndTokenRoundTrip(t *testing.T) {
	f := setup(t)
	path := f.workflow("workflow")
	app := strings.Split(path, "/")[2]
	base := "/apps/" + app
	f.call("POST", path+"/draft", firstDraft, 200)
	f.call("POST", path+"/publish", `{"marked_name":"v1"}`, 200)
	published := f.call("GET", path+"/publish", "", 200)
	draft := f.call("GET", path+"/draft", "", 200)
	token := f.call("POST", base+"/api-keys", "", 201)["token"].(string)

	data := f.call("GET", base+"/export?format=yaml", "", 200)["data"].(string)
	if strings.Contains(data, "unit-secret") || strings.Contains(data, token) || strings.Contains(data, domain.Mask) || strings.Contains(data, "created_by:") {
		t.Fatal("private data exported")
	}
	var doc domain.Document
	if err := dsl.Decode([]byte(data), &doc); err != nil || doc.Workflow == nil || len(doc.Workflow.Environment) != 1 || doc.Workflow.Environment[0].Value != "" || doc.Workflow.Conversation[0].Value != json.Number("0") {
		t.Fatal(err, doc)
	}
	check, _ := json.Marshal(doc)
	plan, err := workflow.CompileDSL(check, "")
	if err != nil || plan.RootID() != "s" || len(plan.NodeIDs()) != 2 {
		t.Fatal(plan, err)
	}
	raw := f.call("GET", base+"/export?format=yaml&include_secret=true", "", 200)["data"].(string)
	if !strings.Contains(raw, "unit-secret-123") || strings.Contains(raw, token) {
		t.Fatal("explicit secret projection")
	}
	f.call("GET", base+"/export?format=yaml&workflow_id="+draft["id"].(string), "", 404)
	f.call("GET", base+"/export?format=yaml&workflow_id="+uuid.NewString(), "", 404)

	status, archive, err := f.send("GET", base+"/export", "")
	if err != nil || status != 200 {
		t.Fatal(status, err)
	}
	if b, err := dsl.Unpack(archive); err != nil || string(b) != data {
		t.Fatal("default export mismatch", err)
	}
	copyID := f.uploadPackage(archive, "New App", 200)["app_id"].(string)
	if copyID == app {
		t.Fatal("reused app id")
	}
	copied := f.call("GET", "/apps/"+copyID+"/workflows/draft", "", 200)
	if copied["hash"] != draft["hash"] || copied["id"] == draft["id"] {
		t.Fatal("draft not copied", copied)
	}
	f.call("GET", "/apps/"+copyID+"/export?format=yaml&workflow_id="+published["id"].(string), "", 404)
	f.uploadPackage(archive[:len(archive)/2], "Bad", 400)

	changed := strings.Replace(raw, "输入", "Modified", 1)
	overwritten := f.importDSL(changed, "Replaced", app, 200)
	if overwritten["status"] != "completed" || overwritten["app_id"] != app || overwritten["app_mode"] != "workflow" || overwritten["current_dsl_version"] != "0.7.0" {
		t.Fatal(overwritten)
	}
	current := f.call("GET", path+"/draft", "", 200)
	if current["id"] != draft["id"] || current["hash"] == draft["hash"] {
		t.Fatal("draft identity or edit lost", current)
	}
	if grant := f.service(token, 200); grant["id"] != app || grant["workflow"] != published["id"] {
		t.Fatal("key or active version changed", grant)
	}
	if prev := f.call("GET", base+"/export?format=yaml&include_secret=true&workflow_id="+published["id"].(string), "", 200)["data"].(string); !strings.Contains(prev, "输入") || strings.Contains(prev, "Modified") || !strings.Contains(prev, "unit-secret-123") {
		t.Fatal("published graph mutated")
	}
	if got := f.call("GET", base+"/export?format=yaml&include_secret=true", "", 200)["data"].(string); !strings.Contains(got, "Modified") || !strings.Contains(got, "unit-secret-123") {
		t.Fatal("draft not updated")
	}

	clone := f.call("POST", base+"/copy", `{"name":"Duplicated"}`, 201)
	if clone["id"] == app || clone["name"] != "Duplicated" {
		t.Fatal(clone)
	}
	if got := f.call("GET", "/apps/"+clone["id"].(string)+"/export?format=yaml&include_secret=true", "", 200)["data"].(string); !strings.Contains(got, "unit-secret-123") {
		t.Fatal("copied app secret missing")
	}
	if keys := f.call("GET", "/apps/"+clone["id"].(string)+"/api-keys", "", 200); len(keys["data"].([]any)) != 0 {
		t.Fatal("copied api keys")
	}
	f.call("POST", path+"/publish", "{}", 200)
	if grant := f.service(token, 200); grant["workflow"] == published["id"] {
		t.Fatal("draft not published")
	}
}

func TestImportVersionConfirmationAndChat(t *testing.T) {
	f := setup(t)
	const chat = `version: 0.7.0
kind: app
app: {mode: chat, name: Chat}
model_config:
  opening_statement: hello
  model: {name: model, provider: example, mode: chat, completion_params: {temperature: 0.7}}
dependencies:
- type: marketplace
  value: {marketplace_plugin_unique_identifier: "owner/model:0.0.1@digest"}
`
	old := f.importDSL(strings.Replace(chat, "0.7.0", "0.6.0", 1), "Old", "", 200)
	if old["status"] != "completed-with-warnings" || len(old["warnings"].([]any)) != 1 {
		t.Fatal(old)
	}
	id := old["app_id"].(string)
	data := f.call("GET", "/apps/"+id+"/export?format=yaml", "", 200)["data"].(string)
	if !strings.Contains(data, "hello") || !strings.Contains(data, "temperature: 0.7") {
		t.Fatal(data)
	}
	if deps := f.call("GET", "/apps/imports/"+id+"/check-dependencies", "", 200)["leaked_dependencies"].([]any); len(deps) != 1 {
		t.Fatal(deps)
	}
	token := f.call("POST", "/apps/"+id+"/api-keys", "", 201)["token"].(string)
	if f.service(token, 200)["id"] != id {
		t.Fatal("chat token")
	}
	newer := f.importDSL(strings.Replace(chat, "0.7.0", "1.0.0", 1), "New", "", 202)
	if newer["app_id"] != nil || newer["status"] != "pending" || f.call("GET", "/apps", "", 200)["total"] != float64(1) {
		t.Fatal(newer)
	}
	confirm := "/apps/imports/" + newer["id"].(string) + "/confirm"
	result := f.call("POST", confirm, "", 200)
	if result["status"] != "completed" || result["id"] != newer["id"] || result["app_id"] == id {
		t.Fatal(result)
	}
	f.call("POST", confirm, "", 400)
	if got := f.call("GET", "/apps", "", 200)["total"]; got != float64(2) {
		t.Fatal(got)
	}
	f.importDSL(chat, "", id, 400)
	f.importDSL(strings.Replace(chat, "mode: chat", "mode: completion", 1), "", "", 400)
	f.importDSL("bad: [", "", "", 400)
	f.call("POST", "/apps/imports", `{"mode":"yaml-url","yaml_url":"http://127.0.0.1/source.yml"}`, 400)
	f.call("POST", "/apps/imports", `{"mode":"yaml-content","yaml_content":"app: {mode: chat, name: Test}","list_mode":"workflow"}`, 400)
	if n := f.call("GET", "/apps", "", 200)["total"]; n != float64(2) {
		t.Fatal(n)
	}
}
