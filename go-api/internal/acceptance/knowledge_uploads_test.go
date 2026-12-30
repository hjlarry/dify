package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKnowledgeUploadSessions(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	id := uuid.NewString()
	const digest = "a-sha-256"
	const idem = "client-upload"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("Idempotency-Key") != "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		var body object
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("body")
			return
		}
		session := object{"id": id, "mode": "multipart", "status": "ready", "expectedSizeBytes": 10, "expiresAt": 120, "multipartPartCount": 1, "multipartPartSizeBytes": 10}
		out := object{"session": session}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/upload-sessions/") && body["knowledgeSpaceId"] != remote {
			t.Error("unbound upload")
		}
		switch r.URL.Path {
		case "/knowledge-spaces/" + remote + "/upload-sessions":
			if body["idempotencyKey"] != idem || body["checksumSha256Base64"] != digest || body["expectedSizeBytes"] != 10.0 || body["fileName"] != "a.md" || body["contentType"] != "text/markdown" || len(body) != 5 {
				t.Error(body)
			}
			w.WriteHeader(201)
		case "/upload-sessions/" + id + "/parts/1/presign":
			if body["checksumSha256Base64"] != digest || body["contentLength"] != 10.0 {
				t.Error(body)
			}
			out = object{"method": "PUT", "expiresAt": 100, "headers": object{"x-storage-param": "ok"}, "url": "https://storage.invalid/signed"}
		case "/upload-sessions/" + id + "/complete":
			part := body["parts"].([]any)[0].(object)
			if part["partNumber"] != 1.0 || part["etag"] != "one" || len(part) != 2 {
				t.Error(part)
			}
			session["status"], session["documentAssetId"] = "completed", "asset"
		case "/upload-sessions/" + id + "/abort":
			if len(body) != 1 {
				t.Error(body)
			}
			session["status"] = "aborted"
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "spaces/" + control + "/upload-sessions"
	path := root + "/" + id
	create := object{"checksum_sha256_base64": digest, "fileName": "a.md", "content_type": "text/markdown", "expectedSizeBytes": 10}
	post := func(p string, body object, key string, code int) object {
		t.Helper()
		return d.spaceRequest("", "POST", p, body, key, code)
	}
	post(root, create, "", 400)
	post(path+"/complete", object{"parts": []object{{"partNumber": 10001, "etag": "oops"}}}, "", 400)
	post(path+"/abort", object{"knowledgeSpaceId": uuid.NewString()}, "", 400)
	post(path+"/parts/-1/presign", object{}, "", 404)
	if calls.Load() != 0 {
		t.Fatal("invalid session request forwarded")
	}
	if res := post(root, create, idem, 201); res["session"].(object)["multipart_part_count"] != 1.0 || res["upload"] != nil {
		t.Fatal(res)
	}
	if res := post(path+"/parts/01/presign", object{"checksumSha256Base64": digest, "content_length": 10}, "", 200); res["method"] != "PUT" || res["headers"].(object)["x-storage-param"] != "ok" {
		t.Fatal(res)
	}
	if res := post(path+"/complete", object{"parts": []object{{"part_number": 1, "etag": "one"}}}, "", 200); res["session"].(object)["document_asset_id"] != "asset" {
		t.Fatal(res)
	}
	if res := post(path+"/abort", object{}, "", 200); res["session"].(object)["status"] != "aborted" {
		t.Fatal(res)
	}
}
