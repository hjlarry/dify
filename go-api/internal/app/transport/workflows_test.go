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
	priv, err := (crypto.LocalKeys{Root: f.auth.Config.StoragePath}).Load(t.Context(), f.tenant, false, public)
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
		res.Body.Close()
		if err != nil || force && res.StatusCode != 200 || !force && res.StatusCode != 400 {
			t.Fatal(err, res.StatusCode, doc)
		}
	}
}
