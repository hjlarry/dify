package acceptance_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) consoleHeaders(path string) map[string]string {
	headers := map[string]string{}
	u, _ := url.Parse(d.URL + path)
	var cookies []string
	for _, c := range d.Client.Jar.Cookies(u) {
		cookies = append(cookies, c.String())
		if c.Name == "csrf_token" {
			headers["X-CSRF-Token"] = c.Value
		}
	}
	headers["Cookie"] = strings.Join(cookies, "; ")
	headers["Authorization"] = ""
	return headers
}

// Service requests never receive the authenticated Console cookies.
func (d *deployment) spaceHTTP(key, method, path string, body any, idempotency string, status int) ([]byte, http.Header) {
	d.T.Helper()
	headers := map[string]string{}
	if idempotency != "" {
		headers["Idempotency-Key"] = idempotency
	}
	if key == "" {
		path = "/console/api/knowledge-fs/" + path
		for k, v := range d.consoleHeaders(path) {
			headers[k] = v
		}
	} else {
		path = "/v1/knowledge-fs/" + path
	}
	return d.service(key, method, path, body, status, headers)
}

func (d *deployment) spaceRequest(key, method, path string, body any, idempotency string, status int) object {
	d.T.Helper()
	data, _ := d.spaceHTTP(key, method, path, body, idempotency, status)
	var row object
	if len(data) > 0 && json.Unmarshal(data, &row) != nil {
		d.T.Fatal("invalid JSON", string(data))
	}
	return row
}

func TestKnowledgeSourceActions(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote, source, run := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	const idem = "local-workflow-write"
	base := "/sources/" + source
	jobs := "/source-workflows/" + run
	flow := object{"id": run, "sourceId": source, "knowledgeSpaceId": remote, "state": "queued", "kind": "crawl", "checkpoint": "initial", "executionAttempts": 0, "maxExecutionAttempts": 3, "progressCompleted": 0, "progressFailed": 0, "progressSkipped": 0, "createdAt": at, "updatedAt": at}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote)
		if !ok || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		var body object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
			t.Error(err)
		}
		out := flow
		wantKey := idem
		switch r.Method + " " + path {
		case "POST " + base + "/test":
			wantKey = ""
			out = object{"valid": true, "error": "private"}
		case "POST " + jobs + "/cancel":
			wantKey = ""
			if body["reason"] != "abort" {
				t.Error(body)
			}
		case "POST " + jobs + "/retry":
			wantKey = ""
		case "POST " + jobs + "/selection":
			if len(body["pageIds"].([]any)) != 1 {
				t.Error(body)
			}
		case "POST " + base + "/sync", "POST " + base + "/crawl-preview":
			if body != nil {
				t.Error(body)
			}
		case "PUT " + base + "/sync-policy":
			wantKey = ""
			if body["expectedRevision"] != float64(1) || body["expectedSourceVersion"] != float64(2) {
				t.Error(body)
			}
			out = object{"id": "p", "sourceId": source, "knowledgeSpaceId": remote, "enabled": true, "mode": "manual", "expectedSourceVersion": 2, "revision": 2, "createdAt": at, "updatedAt": at}
		case "POST " + base + "/crawl-import":
			if body["sourceUrls"].([]any)[0] != "https://example.test" || body["replaceExistingSelection"] != false {
				t.Error(body)
			}
		case "POST " + base + "/workflow-imports":
			if body["items"].([]any)[0].(object)["providerItemId"] == nil {
				t.Error(body)
			}
		case "POST " + base + "/import", "POST " + base + "/import-files":
			wantKey = ""
			if body["pages"] == nil && body["files"] == nil {
				t.Error(body)
			}
			out = object{"documents": []any{}, "failed": []any{}, "skipped": []any{}}
		default:
			t.Error(path)
		}
		if r.Header.Get("Idempotency-Key") != wantKey {
			t.Error("wrong key", path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "spaces/" + control
	d.JSON("PUT", "knowledge-fs/"+root+"/external-access", object{"service_api_enabled": true, "agent_enabled": false, "workflow_enabled": false}, 200)
	key := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	for _, token := range []string{"", key} {
		d.spaceRequest(token, "POST", root+base+"/sync", nil, "", 400)
		d.spaceRequest(token, "POST", root+base+"/sync", nil, "short", 400)
		d.spaceRequest(token, "POST", root+jobs+"/selection", object{"pageIds": []string{}}, idem, 400)
		d.spaceRequest(token, "PUT", root+base+"/sync-policy", object{"enabled": true, "mode": "custom", "expectedRevision": 1, "expectedSourceVersion": 2}, idem, 400)
	}
	if calls.Load() != 0 {
		t.Fatal("invalid operation sent")
	}

	for _, token := range []string{"", key} {
		for _, row := range []struct {
			method, path string
			input        any
			status       int
		}{
			{"POST", base + "/test", nil, 200},
			{"POST", base + "/sync", nil, 202},
			{"POST", base + "/crawl-preview", nil, 202},
			{"POST", base + "/crawl-import", object{"sourceUrls": []string{" https://example.test "}}, 202},
			{"POST", base + "/workflow-imports", object{"kind": "online-drive-import", "items": []object{{"id": "x", "provider_item_id": "y", "name": "file"}}}, 202},
			{"POST", jobs + "/selection", object{"page_ids": []string{"p"}}, 202},
			{"POST", jobs + "/cancel", object{"reason": "abort"}, 200},
			{"PUT", base + "/sync-policy", object{"enabled": true, "mode": "manual", "expected_revision": 1, "expected_source_version": 2}, 200},
		} {
			resp := d.spaceRequest(token, row.method, root+row.path, row.input, idem, row.status)
			if row.status == 202 && resp["id"] != run || resp["error"] != nil {
				t.Fatal(resp)
			}
		}
		status := 200
		if token != "" {
			status = 202
			d.spaceRequest(token, "POST", root+base+"/crawl", nil, idem, 202)
			d.spaceRequest(token, "POST", root+jobs+"/retry", nil, idem, 200)
		}
		d.spaceRequest(token, "POST", root+base+"/import", object{"pages": []object{{"pageId": "page", "workspaceId": "wiki", "type": "page"}}}, idem, status)
		d.spaceRequest(token, "POST", root+base+"/import-files", object{"files": []object{{"id": "id", "name": "用户手册"}}}, idem, status)
	}
	if calls.Load() != 22 {
		t.Fatal(calls.Load())
	}
}
