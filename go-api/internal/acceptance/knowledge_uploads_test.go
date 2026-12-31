package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"io"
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
func TestKnowledgeSmallUploads(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	id := uuid.NewString()
	const data = "文档\x00\xff"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/upload-sessions/"+id+"/small-file" || r.URL.Query().Get("knowledgeSpaceId") != remote || r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Error(r.URL)
		}
		body, err := io.ReadAll(r.Body)
		if string(body) != data || err != nil {
			t.Error("bad bytes", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"session": object{"id": id, "mode": "small_fallback", "status": "completed", "expectedSizeBytes": len(data), "expiresAt": 120, "documentAssetId": "asset"}})
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.env = append(d.env, "KNOWLEDGE_FS_CAPABILITY_V2_MAX_TTL_SECONDS=10")
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	path := "knowledge-fs/spaces/" + control + "/upload-sessions/" + id + "/small-file"
	d.consoleArchive(path, "a.txt", nil, 422)
	d.Do("POST", "/console/api/"+path, "text/plain", strings.NewReader(data), 422)
	d.Do("POST", "/console/api/"+path, "multipart/form-data; boundary=x", strings.NewReader(strings.Repeat("x", 16<<20)), 413)
	if calls.Load() != 0 {
		t.Fatal("invalid upload reached storage")
	}
	got := d.consoleArchive(path, "a.txt", []byte(data), 200)["session"].(object)
	if got["document_asset_id"] != "asset" || got["status"] != "completed" || calls.Load() != 1 {
		t.Fatal(got)
	}
	var renewals int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_fs_capability_issuance_reservations WHERE control_space_id=$1 AND row_version=3`, control).Scan(&renewals); err != nil || renewals != 1 {
		t.Fatal(renewals, err)
	}
}

func TestKnowledgeStagedClaim(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	id, asset, job := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var starts, completes atomic.Int32
	var staged atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body object
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		session := object{"id": id, "mode": "small_fallback", "status": "ready", "expectedSizeBytes": 4, "expiresAt": 120}
		switch r.URL.Path {
		case "/knowledge-spaces/" + remote + "/upload-sessions":
			starts.Add(1)
			if body["idempotencyKey"] != "staged-upload:"+staged.Load().(string) || body["expectedSizeBytes"] != 4.0 || body["fileName"] != "staged.md" || body["contentType"] != "text/markdown" || len(body) != 5 {
				t.Error(body)
			}
			w.WriteHeader(201)
		case "/upload-sessions/" + id + "/complete":
			if body["knowledgeSpaceId"] != remote || len(body) != 1 {
				t.Error(body)
			}
			if completes.Add(1) == 1 {
				http.Error(w, "transient", http.StatusServiceUnavailable)
				return
			}
			session["status"], session["documentAssetId"], session["compilationJobId"] = "completed", asset, job
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(object{"session": session})
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	stop := d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	path := "spaces/" + control + "/documents"
	upload := d.consoleArchive("knowledge-fs/uploads", "staged.md", []byte("body"), 201)["id"].(string)
	staged.Store(upload)
	claim := func(status int) object {
		return d.spaceRequest("", "POST", path, object{"upload_id": upload}, "", status)
	}
	d.spaceRequest("", "POST", path, object{"upload_id": upload, "session_id": id}, "", 400)
	d.spaceRequest("", "POST", path, object{"upload_id": uuid.NewString()}, "", 404)
	claim(503)
	if got := d.spaceRequest("", "DELETE", "uploads/"+upload, nil, "", 409); got["code"] != "conflict" {
		t.Fatal(got)
	}
	var state, prepared string
	if err := db.QueryRow(t.Context(), "SELECT status,upload_session_id::text FROM knowledge_fs_staged_uploads WHERE id=$1 AND last_error_code IS NOT NULL", upload).Scan(&state, &prepared); err != nil || state != "failed" || prepared != id {
		t.Fatal(state, prepared, err)
	}
	stop()
	d.start("api")
	for range 2 {
		got := claim(202)
		if got["upload_id"] != upload || got["document_asset_id"] != asset || got["compilation_job_id"] != job || got["status"] != "accepted" || len(got) != 4 {
			t.Fatal(got)
		}
	}
	d.spaceRequest("", "POST", "spaces/"+uuid.NewString()+"/documents", object{"upload_id": upload}, "", 409)
	d.spaceHTTP("", "DELETE", "uploads/"+upload, nil, "", 409)
	if starts.Load() != 1 || completes.Load() != 2 {
		t.Fatal(starts.Load(), completes.Load())
	}
}
