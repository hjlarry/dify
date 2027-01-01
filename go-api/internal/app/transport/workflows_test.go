package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const draftGraph = `{"nodes":[{"id":"s","data":{"type":"start","title":"输入","variables":[]}},{"id":"e","data":{"type":"end","outputs":[]}}],"edges":[{"id":"same","source":"s","target":"e"}]}`
const firstDraft = `{"graph":` + draftGraph + `,"features":{},"conversation_variables":[{"id":"cv","name":"score","value_type":"number","value":0}],"environment_variable_patch":{"environment_variables":[{"id":"token","name":"KEY","value_type":"secret","value":"unit-secret-123"}]}}`

func (f *fixture) workflow(mode string) string {
	item := f.call("POST", "/apps", fmt.Sprintf(`{"name":"API","mode":%q}`, mode), 201)
	return "/apps/" + item["id"].(string) + "/workflows"
}

func TestPublishWorkflowVersion(t *testing.T) {
	f := setup(t)
	path := f.workflow("workflow")
	app := strings.Split(path, "/")[2]
	draft, publish := path+"/draft", path+"/publish"
	if res := f.call("GET", draft, "", 404); res["code"] != "draft_workflow_not_exist" {
		t.Fatal(res)
	}
	if res := f.call("GET", publish, "", 200); res != nil {
		t.Fatal(res)
	}
	f.call("POST", draft, `{"graph":{"nodes":[],"edges":[]},"features":{}}`, 400)
	f.call("POST", draft, `{"graph":{"nodes":[{"data":{"type":"start"}},{"data":{"type":"trigger-plugin"}}]},"features":{}}`, 400)
	f.call("POST", draft, `{"graph":{"nodes":[{"data":{"type":"start","upload":{"transfer_method":"local_file","upload_file_id":"00000000-1111-4000-8000-111111111111"}}}]},"features":{}}`, 400)
	var wg sync.WaitGroup
	var successes atomic.Int32
	for range 10 {
		wg.Go(func() {
			status, b, err := f.send("POST", draft, firstDraft)
			if err != nil {
				t.Error(err)
				return
			}
			switch status {
			case 200:
				successes.Add(1)
			case 409:
				if !strings.Contains(string(b), "draft_workflow_not_sync") {
					t.Error(string(b))
				}
			default:
				t.Error(status, string(b))
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("initial commits %d", successes.Load())
	}
	initial := f.call("GET", draft, "", 200)
	hash, err := domain.GraphHash([]byte(draftGraph))
	if err != nil || initial["hash"] != hash || initial["version_number"] != nil || initial["created_by"].(map[string]any)["id"] != f.account {
		t.Fatal(err, initial)
	}
	if initial["environment_variables"].([]any)[0].(map[string]any)["value"] != domain.Mask {
		t.Fatal("secret exposed")
	}
	var public, ciphertext string
	err = f.db.QueryRow(t.Context(), `SELECT t.encrypt_public_key,w.environment_variables::jsonb->'KEY'->>'value'
        FROM workflows w JOIN tenants t ON t.id=w.tenant_id WHERE w.id=$1`, initial["id"]).Scan(&public, &ciphertext)
	if err != nil || ciphertext == "" || strings.Contains(ciphertext, "unit-secret") {
		t.Fatal("unprotected variable", err)
	}
	priv, err := (crypto.CredentialKeys{Root: f.auth.Config.StoragePath}).Load(t.Context(), f.tenant, false, public)
	if err != nil {
		t.Fatal(err)
	}
	if value, err := crypto.DecryptToken(ciphertext, priv); err != nil || value != "unit-secret-123" {
		t.Fatal("decryption failed", err)
	}
	if len(f.call("GET", path, "", 200)["items"].([]any)) != 0 {
		t.Fatal("history before publishing")
	}
	f.call("POST", publish, `{"marked_name":"release 1","marked_comment":"第一版"}`, 200)
	first := f.call("GET", publish, "", 200)
	firstID := first["id"].(string)
	if first["hash"] != hash || first["version_number"] != float64(1) || first["marked_comment"] != "第一版" || firstID == initial["id"] {
		t.Fatal(first)
	}
	token := f.call("POST", "/apps/"+app+"/api-keys", "", 201)["token"].(string)
	if f.service(token, 200)["workflow"] != firstID {
		t.Fatal("publication pointer")
	}
	f.call("DELETE", path+"/"+firstID, "", 400)
	f.call("DELETE", path+"/"+initial["id"].(string), "", 400)
	f.call("POST", path+"/"+initial["id"].(string)+"/restore", "", 400)
	f.call("GET", path+"?user_id="+uuid.NewString(), "", 403)
	f.call("POST", draft, firstDraft, 409)
	successes.Store(0)
	for i := range 9 {
		wg.Go(func() {
			graph := strings.Replace(draftGraph, "输入", fmt.Sprint("input-", i), 1)
			in := fmt.Sprintf(`{"graph":%s,"features":{},"hash":%q,"environment_variable_patch":{"environment_variables":[{"id":"token","name":"RENAMED","value_type":"secret","value":"********************"}]}}`, graph, hash)
			status, b, err := f.send("POST", draft, in)
			if err != nil || status != 200 && status != 409 {
				t.Error(err, status, string(b))
			}
			if status == 200 {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	edited := f.call("GET", draft, "", 200)
	if successes.Load() != 1 || edited["hash"] == hash || edited["id"] != initial["id"] {
		t.Fatal("stale overwrite", successes.Load(), edited)
	}
	var renamed string
	err = f.db.QueryRow(t.Context(), `SELECT environment_variables::jsonb->'RENAMED'->>'value' FROM workflows WHERE id=$1`, initial["id"]).Scan(&renamed)
	if err != nil || renamed != ciphertext {
		t.Fatal("lost secret", err)
	}
	// A DB failure after creating the version must roll back the publication
	// pointer and the counter along with the new version.
	pgtest.Exec(t, f.db, fmt.Sprintf(`ALTER TABLE apps ADD CONSTRAINT block_swap CHECK (workflow_id='%s')`, firstID))
	f.call("POST", publish, "{}", 503)
	if f.service(token, 200)["workflow"] != firstID {
		t.Fatal("failed publish became active")
	}
	pgtest.Exec(t, f.db, `ALTER TABLE apps DROP CONSTRAINT block_swap`)
	for range 8 {
		wg.Go(func() {
			status, b, err := f.send("POST", publish, "{}")
			if err != nil || status != 200 {
				t.Error("publish", status, string(b), err)
			}
		})
	}
	wg.Wait()
	active := f.call("GET", publish, "", 200)
	if active["version_number"] != float64(9) || active["hash"] != edited["hash"] || active["id"] != f.service(token, 200)["workflow"] {
		t.Fatal(active)
	}
	history := f.call("GET", path+"?limit=3", "", 200)
	if history["has_more"] != true || len(history["items"].([]any)) != 3 || history["items"].([]any)[0].(map[string]any)["version"] != "draft" {
		t.Fatal(history)
	}
	named := f.call("GET", path+"?named_only=true", "", 200)["items"].([]any)
	if len(named) != 1 || named[0].(map[string]any)["hash"] != hash {
		t.Fatal("published graph mutated")
	}
	other := f.workflow("advanced-chat")
	f.call("POST", other+"/"+firstID+"/restore", "", 404)
	f.call("PATCH", other+"/"+firstID, `{"marked_name":"denied"}`, 404)
	f.call("DELETE", other+"/"+firstID, "", 404)
	patched := f.call("PATCH", path+"/"+firstID, `{"marked_name":"stable"}`, 200)
	if patched["marked_name"] != "stable" || patched["hash"] != hash {
		t.Fatal(patched)
	}
	f.call("POST", path+"/"+firstID+"/restore", "", 200)
	if restored := f.call("GET", draft, "", 200); restored["hash"] != hash || restored["id"] != initial["id"] || restored["environment_variables"].([]any)[0].(map[string]any)["name"] != "KEY" {
		t.Fatal(restored)
	}
	if f.service(token, 200)["workflow"] != active["id"] {
		t.Fatal("restore must not change active publication")
	}
	f.call("DELETE", path+"/"+firstID, "", 204)
	f.call("POST", publish, "{}", 200)
	if f.call("GET", publish, "", 200)["version_number"] != float64(10) {
		t.Fatal("reused version")
	}
}

func TestDraftBeaconValidation(t *testing.T) {
	f := setup(t)
	path := f.workflow("advanced-chat") + "/draft"
	for _, force := range []bool{false, true} {
		body := fmt.Sprintf(`{"graph":{"nodes":[],"edges":[]},"features":{},"force":%t}`, force)
		req, err := http.NewRequestWithContext(t.Context(), "POST", f.base+"/console/api"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
		res, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		err = json.NewDecoder(res.Body).Decode(&doc)
		_ = res.Body.Close()
		if err != nil || force && res.StatusCode != 200 || !force && res.StatusCode != 400 {
			t.Fatal(err, res.StatusCode, doc)
		}
	}
}

func TestClassicCanvasGraphOnlySave(t *testing.T) {
	f := setup(t)
	draft := f.workflow("advanced-chat") + "/draft"
	// A classic canvas can still flush a save after its workspace switches
	// to Go. Creation seeds the whole draft, including variables.
	first := strings.Replace(firstDraft, `{"graph":`, `{"_is_collaborative":true,"graph":`, 1)
	created := f.call("POST", draft, first, 200)
	f.call("POST", draft+"/features", `{"features":{"opening_statement":"newer"}}`, 200)
	f.call("POST", draft+"/conversation-variables", `{"conversation_variables":[{"id":"cv","name":"score","value_type":"number","value":5}]}`, 200)

	// The graph hash does not include the separately saved settings. An old
	// copy of either field in the page-close request must not replace them.
	graph := strings.Replace(draftGraph, "输入", "Updated", 1)
	body := fmt.Sprintf(`{"_is_collaborative":true,"graph":%s,"features":{"opening_statement":"old"},"conversation_variables":[],"hash":%q,"environment_variable_patch":{"environment_variables":[{"id":"level","name":"LEVEL","value_type":"number","value":3}]}}`, graph, created["hash"])
	f.call("POST", draft, strings.Replace(body, "_is_collaborative", "unexpected", 1), 422)
	f.call("POST", draft, strings.Replace(body, `{"opening_statement":"old"}`, `[]`, 1), 422)
	saved := f.call("POST", draft, body, 200)
	f.call("POST", draft, body, 409)
	doc := f.call("GET", draft, "", 200)
	if saved["hash"] == created["hash"] || saved["hash"] != doc["hash"] || doc["features"].(map[string]any)["opening_statement"] != "newer" {
		t.Fatal(doc)
	}
	vars := doc["conversation_variables"].([]any)
	if len(vars) != 1 || fmt.Sprint(vars[0].(map[string]any)["value"]) != "5" || len(doc["environment_variables"].([]any)) != 2 {
		t.Fatal(doc)
	}

	normal := fmt.Sprintf(`{"_is_collaborative":false,"graph":%s,"features":{},"conversation_variables":[],"hash":%q}`, graph, saved["hash"])
	f.call("POST", draft, normal, 200)
	doc = f.call("GET", draft, "", 200)
	if len(doc["features"].(map[string]any)) != 0 || len(doc["conversation_variables"].([]any)) != 0 {
		t.Fatal(doc)
	}
}

func TestDraftDefinitionIsolation(t *testing.T) {
	f := setup(t)
	draft := f.workflow("advanced-chat") + "/draft"
	original := f.call("POST", draft, firstDraft, 200)
	conv, env := draft+"/conversation-variables", draft+"/environment-variables"
	f.call("POST", env, `{"environment_variables":[],"deleted_environment_variable_ids":["token"]}`, 400)
	f.call("POST", env, `{"environment_variables":[{"name":"new","value_type":"string","value":"x"}],"patch":true}`, 400)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			payload := fmt.Sprintf(`{"environment_variables":[{"id":"id%d","name":"n%d","value_type":"number","value":%d}],"patch":true}`, i, i, i)
			if status, b, err := f.send("POST", env, payload); status != 200 || err != nil {
				t.Error(status, string(b), err)
			}
		})
	}
	for path, body := range map[string]string{draft + "/features": `{"features":{"opening_statement":"你好"}}`,
		conv: `{"conversation_variables":[{"name":"a","id":"a","value_type":"number","value":2}]}`} {
		wg.Go(func() {
			if status, b, err := f.send("POST", path, body); status != 200 || err != nil {
				t.Error(status, string(b), err)
			}
		})
	}
	wg.Wait()
	doc := f.call("GET", draft, "", 200)
	if doc["hash"] != original["hash"] || doc["features"].(map[string]any)["opening_statement"] != "你好" || len(doc["environment_variables"].([]any)) != 7 || len(doc["conversation_variables"].([]any)) != 1 {
		t.Fatal(doc)
	}
	items := f.call("GET", env, "", 200)["items"].([]any)
	if len(items) != 7 || items[0].(map[string]any)["value"] != domain.Mask {
		t.Fatal(items)
	}
	f.call("POST", env, `{"environment_variables":[{"id":"token","name":"new_name","value_type":"secret","value":"********************"}]}`, 200)
	if envs := f.call("GET", env, "", 200)["items"].([]any); len(envs) != 1 || envs[0].(map[string]any)["value"] != domain.Mask {
		t.Fatal(envs)
	}
	f.call("POST", env, `{"environment_variables":[],"deleted_environment_variable_ids":["token"],"patch":true}`, 200)
	if len(f.call("GET", env, "", 200)["items"].([]any)) != 0 {
		t.Error("delete ignored")
	}
	v := f.call("GET", conv, "", 200)["items"].([]any)[0].(map[string]any)
	if v["value"] != float64(2) || v["value_type"] != "number" || v["edited"] != false {
		t.Fatal(v)
	}
	pgtest.Exec(t, f.db, "UPDATE workflow_draft_variables SET value='8',last_edited_at=now() WHERE id=$1", v["id"])
	other := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,name,email) VALUES ($1,'Other','other@example.test')", other)
	pgtest.Exec(t, f.db, `INSERT INTO tenant_account_joins(account_id,tenant_id,role,current) VALUES($1,$2,'editor',true)`, other, f.tenant)
	mine := f.call("GET", conv, "", 200)["items"].([]any)[0].(map[string]any)
	if mine["value"] != float64(8) || mine["edited"] != true {
		t.Fatal(mine)
	}
	forUser, err := f.store.DebugConversation(t.Context(), domain.Scope{Tenant: f.tenant, App: strings.Split(draft, "/")[2], Account: other})
	if err != nil || len(forUser) != 1 || forUser[0]["id"] == mine["id"] || string(forUser[0]["value"].(json.RawMessage)) != "2" {
		t.Fatal(forUser, err)
	}
}

func TestWorkflowStudioDefaults(t *testing.T) {
	t.Setenv("HTTP_REQUEST_MAX_READ_TIMEOUT", "123")
	t.Setenv("SSRF_DEFAULT_MAX_RETRIES", "4")
	f := setup(t)
	path := f.workflow("workflow") + "/default-workflow-block-configs"
	list := func(p string) []map[string]any {
		t.Helper()
		code, body, err := f.send("GET", p, "")
		var out []map[string]any
		if code != 200 || err != nil || json.Unmarshal(body, &out) != nil {
			t.Fatal(p, code, err, string(body))
		}
		return out
	}
	if schema := list("/spec/schema-definitions"); len(schema) != 6 || schema[0]["schema"] == nil {
		t.Fatal("schema definitions", len(schema))
	}
	items := list(path)
	if len(items) != 10 || items[0]["type"] != "llm" || items[1]["model"] == nil {
		t.Fatal(len(items))
	}
	req := f.call("GET", path+"/http-request", "", 200)
	if req["config"].(map[string]any)["timeout"].(map[string]any)["read"] != float64(123) || req["retry_config"].(map[string]any)["max_retries"] != float64(4) {
		t.Fatal(req)
	}
	lang := func(suffix string) string {
		return f.call("GET", path+"/code"+suffix, "", 200)["config"].(map[string]any)["code"].(string)
	}
	if !strings.Contains(lang("?q=%7B%22code_language%22%3A%22javascript%22%7D"), "function main") || !strings.Contains(lang(""), "def main") {
		t.Fatal("code templates leaked across calls")
	}
	f.call("GET", path+"/code?q=invalid", "", 400)
	for _, key := range []string{"unknown", "human-input", "start"} {
		if d := f.call("GET", path+"/"+key, "", 200); len(d) != 0 {
			t.Fatal(key, d)
		}
	}
	f.call("GET", strings.Replace(path, strings.Split(path, "/")[2], uuid.NewString(), 1), "", 404)
}

func TestPublishVariableWarning(t *testing.T) {
	f := setup(t)
	path := f.workflow("workflow")
	body := `{"graph":{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"p","data":{"type":"code"}},{"id":"c","data":{"type":"end","outputs":[{"value_selector":["p","result"]}]}}],"edges":[{"source":"s","target":"c"}]},"features":{}}`
	f.call("POST", path+"/draft", body, 200)
	out := f.call("POST", path+"/publish", "{}", 200)
	if out["result"] != "success" || !strings.Contains(fmt.Sprint(out["warning"]), `"c" ← "p"`) {
		t.Fatal(out)
	}
	path = f.workflow("workflow")
	f.call("POST", path+"/draft", firstDraft, 200)
	if _, ok := f.call("POST", path+"/publish", "{}", 200)["warning"]; ok {
		t.Fatal("unexpected warning on a safe graph")
	}
}
