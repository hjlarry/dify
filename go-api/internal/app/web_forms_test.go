package app_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestShareFormLinksAndResume(t *testing.T) {
	h := shareHost(t, workflowtest.ApprovalGraph)
	db := h.Storage.PG
	frames := h.stream("POST", "workflows/run", obj{"inputs": obj{"text": "Info"}})
	last := frames[len(frames)-1]
	if last["event"] != "workflow_paused" {
		t.Fatal(last)
	}
	ask := frames[len(frames)-2]["data"].(obj)
	id := ask["form_id"].(string)
	endpoint := "workflow/" + last["workflow_run_id"].(string) + "/events?include_state_snapshot=true"
	snapshot := h.stream("GET", endpoint, nil)
	if snapshot[len(snapshot)-1]["event"] != "workflow_paused" {
		t.Fatal(snapshot)
	}
	web := "form/human_input/" + ask["form_token"].(string)
	var mail string
	if err := db.QueryRow(t.Context(), `SELECT access_token FROM human_input_form_recipients WHERE form_id=$1 AND recipient_type IN ('email_member','email_external')`, id).Scan(&mail); err != nil {
		t.Fatal(err)
	}
	email := "form/human_input/" + mail
	token := h.token
	h.token = ""
	h.web("GET", "form/human_input/unknown", nil, 404)
	page := h.web("GET", web, nil, 200)
	if page["form_content"] != "Info {{#$output.note#}}" || page["resolved_default_values"].(obj)["note"] != "Info" || page["site"].(obj)["end_user_id"] != nil || page["site"].(obj)["app_id"] != h.app {
		t.Fatal(page)
	}
	h.web("POST", web, obj{"inputs": obj{"note": "hi"}, "action": "bad"}, 400)
	pgtest.Exec(t, db, "UPDATE apps SET enable_site=false WHERE id=$1", h.app)
	if p := h.web("GET", email, nil, 200); p["site"].(obj)["enable_site"] != false {
		t.Fatal(p)
	}
	body := obj{"inputs": obj{"note": "已处理"}, "action": "ok", "user": "spoof"}
	h.web("POST", email, body, 200)
	h.web("POST", web, body, 412)
	h.web("GET", email, nil, 412)
	var attributed bool
	if err := db.QueryRow(t.Context(), `SELECT submission_user_id IS NOT NULL OR submission_end_user_id IS NOT NULL FROM human_input_forms WHERE id=$1 AND tenant_id=$2`, id, h.Tenant).Scan(&attributed); err != nil || attributed {
		t.Fatal(attributed, err)
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_site=true WHERE id=$1", h.app)
	h.token = token
	frames = h.stream("GET", endpoint+"&continue_on_pause=true", nil)
	last = frames[len(frames)-1]
	if last["event"] != "workflow_finished" || last["data"].(obj)["outputs"].(obj)["answer"] != "Info 已处理" {
		t.Fatal(last)
	}
}

func TestWebFormRateLimit(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	h.token = ""
	for range 30 {
		h.web("GET", "form/human_input/unknown", nil, 404)
	}
	if v := h.web("GET", "form/human_input/other", nil, 429); v["code"] != "web_form_rate_limit_exceeded" {
		t.Fatal(v)
	}
	h.web("POST", "form/human_input/unknown", obj{"action": "ok", "inputs": obj{}}, 404)
}

func TestWebFormScopedUploads(t *testing.T) {
	graph := strings.Replace(workflowtest.ApprovalGraph, `"type":"paragraph","output_variable_name":"note","default":{"type":"variable","selector":["s","text"]}`, `"type":"file-list","output_variable_name":"note","allowed_file_types":["image"],"number_limits":1,"allowed_file_upload_methods":["local_file"]`, 1)
	h := shareHost(t, graph)
	owner := h.web("GET", "site", nil, 200)["end_user_id"]
	open := func() (string, string) {
		frames := h.stream("POST", "workflows/run", obj{"inputs": obj{"text": "review"}})
		ask := frames[len(frames)-2]["data"].(obj)
		target := "form/human_input/" + ask["form_token"].(string)
		grant := h.web("POST", target+"/upload-token", nil, 200)
		if grant["expires_at"] != ask["expiration_time"] || !strings.HasPrefix(grant["upload_token"].(string), "hitl_upload_") {
			t.Fatal(grant)
		}
		return target, grant["upload_token"].(string)
	}
	first, token := open()
	second, _ := open()
	passport := h.token
	h.token = ""
	upload := func(auth, name string, status int) obj {
		t.Helper()
		buf := &bytes.Buffer{}
		m := multipart.NewWriter(buf)
		part, err := m.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("image bytes")); err != nil {
			t.Fatal(err)
		}
		if err = m.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), "POST", h.URL+"/api/human-input-forms/files", buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", m.FormDataContentType())
		req.Header.Set("Authorization", auth)
		res, err := h.guest.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var data obj
		if err = json.NewDecoder(res.Body).Decode(&data); err != nil || res.StatusCode != status {
			t.Fatal(res.Status, data, err)
		}
		return data
	}
	upload("", "file.png", 401)
	upload("Bearer other", "file.png", 400)
	upload("Bearer hitl_upload_bad", "file.png", 403)
	file := upload("Bearer "+token, "file.png", 201)
	if file["created_by"] != owner || file["tenant_id"] != h.Tenant {
		t.Fatal(file)
	}
	body := func(id any) obj {
		return obj{"action": "ok", "inputs": obj{"note": []any{obj{"transfer_method": "local_file", "type": "image", "upload_file_id": id, "url": "https://example.org/ignored"}}}}
	}
	h.web("POST", second, body(file["id"]), 400)
	fake := upload("Bearer "+token, "file.txt", 201)
	h.web("POST", first, body(fake["id"]), 400)
	// Simulate the gap between resolving the grant and finishing a slow write.
	ctx := t.Context()
	grant, err := h.w.ResolveFormUpload(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := h.w.Knowledge.Files.SaveVisitor(ctx, h.Tenant, h.app, owner.(string), files.FileInput{Name: "late.png", Data: []byte("late")}, false)
	if err != nil {
		t.Fatal(err)
	}
	h.web("POST", first, body(file["id"]), 200)
	if err = h.w.AttachFormFile(ctx, token, grant, pending.ID); err == nil {
		t.Fatal("upload attached after form submission")
	}
	if err = h.w.Knowledge.Files.Discard(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if _, err = h.w.Knowledge.Files.Store.Upload(ctx, h.Tenant, pending.ID); err == nil {
		t.Fatal("rejected file retained")
	}
	published, err := h.w.Knowledge.Files.Store.Upload(ctx, h.Tenant, file["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if err = h.w.Knowledge.Files.Discard(ctx, published); err != nil {
		t.Fatal(err)
	}
	if _, err = h.w.Knowledge.Files.Store.Upload(ctx, h.Tenant, published.ID); err != nil {
		t.Fatal("accepted file removed", err)
	}
	var run string
	if err = h.Storage.PG.QueryRow(ctx, `SELECT f.workflow_run_id::text FROM human_input_forms f JOIN human_input_form_upload_tokens u ON u.form_id=f.id WHERE u.token=$1`, token).Scan(&run); err != nil {
		t.Fatal(err)
	}
	h.token = passport
	frames := h.stream("GET", "workflow/"+run+"/events?include_state_snapshot=true&continue_on_pause=true", nil)
	if end := frames[len(frames)-1]; end["event"] != "workflow_finished" || end["data"].(obj)["status"] != "succeeded" {
		t.Fatal(end)
	}
	h.token = ""
	upload("Bearer "+token, "late.png", 412)
	h.web("POST", first+"/upload-token", nil, 412)
}
