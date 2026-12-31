package app_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestFileUploadAndPreview(t *testing.T) {
	t.Setenv("UPLOAD_FILE_EXTENSION_BLACKLIST", "exe")
	const graph = `{"nodes":[{"id":"s","data":{"type":"start"}}],"edges":[]}`
	h := shareHost(t, graph)
	db, ctx := h.Storage.PG, t.Context()
	multipartBody := func(name, media string) (string, *bytes.Buffer) {
		t.Helper()
		b := new(bytes.Buffer)
		w := multipart.NewWriter(b)
		part, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {media}, "Content-Disposition": {fmt.Sprintf(`form-data; name="file"; filename="%s"`, name)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("hello 文件")); err != nil {
			t.Fatal(err)
		}
		if err = w.WriteField("user", "external"); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return w.FormDataContentType(), b
	}
	send := func(base, name, media string, status int) obj {
		t.Helper()
		content, body := multipartBody(name, media)
		var b []byte
		if base == "/console/api" {
			b = h.Do("POST", base+"/files/upload", content, body, status)
		} else {
			b, _ = h.request("POST", base+"/files/upload", content, body, base == "/v1", status)
		}
		var d obj
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err, string(b))
		}
		return d
	}
	account := send("/console/api", "test.txt", "text/plain", 201)
	if account["created_by"] != h.Account || h.JSON("GET", "files/"+account["id"].(string)+"/preview", nil, 200)["content"] != "hello 文件" {
		t.Fatal(account)
	}
	if doc := send("/v1", "note.txt", "", 415); doc["code"] != "unsupported_file_type" {
		t.Fatal(doc)
	}
	for _, base := range []string{"/console/api", "/api", "/v1"} {
		doc := send(base, "bad.EXE", "application/octet-stream", 400)
		want := "The file extension is blocked for security reasons."
		if base == "/console/api" {
			want = "File extension '.exe' is not allowed for security reasons"
		}
		if doc["code"] != "file_extension_blocked" || doc["message"] != want {
			t.Fatal(base, doc)
		}
	}
	for _, base := range []string{"/v1", "/api"} {
		d := send(base, "文件.txt", "text/plain", 201)
		file := d["id"].(string)
		var role, session string
		err := db.QueryRow(ctx, `SELECT f.created_by_role,e.session_id FROM upload_files f JOIN end_users e ON f.created_by=e.id AND f.tenant_id=e.tenant_id WHERE f.id=$1 AND e.app_id=$2 AND e.id=$3`, file, h.app, d["created_by"]).Scan(&role, &session)
		if err != nil || role != "end_user" || session != map[string]string{"/api": "guest", "/v1": "external"}[base] || d["tenant_id"] != h.Tenant || d["size"] != float64(len("hello 文件")) {
			t.Fatal(role, session, d, err)
		}
		uri := "/v1/files/" + file + "/preview"
		if b, _ := h.request("GET", uri, "", nil, true, 404); !bytes.Contains(b, []byte("file_not_found")) {
			t.Fatal(string(b))
		}
		attach := func(app string) {
			t.Helper()
			m := uuid.NewString()
			pgtest.Exec(t, db, `INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
       VALUES($1,$2,gen_random_uuid(),'{}','','[]',0,'',0,'USD','api')`, m, app)
			pgtest.Exec(t, db, `INSERT INTO message_files(message_id,type,transfer_method,upload_file_id,created_by_role,created_by) VALUES($1,'document','local_file',$2,'end_user',$3)`, m, file, d["created_by"])
		}
		attach(uuid.NewString())
		if b, _ := h.request("GET", uri, "", nil, true, 403); !bytes.Contains(b, []byte("file_access_denied")) {
			t.Fatal(string(b))
		}
		attach(h.app)
		b, headers := h.request("GET", uri, "", nil, true, 200)
		if string(b) != "hello 文件" || headers.Get("Content-Type") != "text/plain" || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Cache-Control") != "public, max-age=3600" {
			t.Fatal(string(b), headers)
		}
		_, headers = h.request("GET", uri+"?as_attachment=1", "", nil, true, 200)
		if headers.Get("Content-Type") != "application/octet-stream" || !strings.Contains(headers.Get("Content-Disposition"), "filename*=UTF-8''%E6%96%87%E4%BB%B6.txt") {
			t.Fatal(headers)
		}
		pgtest.Exec(t, db, "UPDATE upload_files SET mime_type='image/svg+xml',extension='svg' WHERE id=$1", file)
		_, headers = h.request("GET", uri, "", nil, true, 200)
		if headers.Get("Content-Disposition") != "inline" || !strings.Contains(headers.Get("Content-Security-Policy"), "sandbox") {
			t.Fatal(headers)
		}
		pgtest.Exec(t, db, "UPDATE upload_files SET mime_type='text/plain',name='page.html',extension='txt' WHERE id=$1", file)
		_, headers = h.request("GET", uri, "", nil, true, 200)
		if headers.Get("Content-Type") != "application/octet-stream" {
			t.Fatal(headers)
		}
		pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=gen_random_uuid() WHERE id=$1", file)
		h.request("GET", uri, "", nil, true, 403)
	}
}

func TestRemoteFileAdmission(t *testing.T) {
	h := shareHost(t, `{"nodes":[],"edges":[]}`)
	for _, client := range []func(string, string, any, int) obj{h.web, h.JSON} {
		if x := client("GET", "remote-files/http%3A%2F%2F127.0.0.1%2Fa%3Fnumber%3D1&second=2", nil, 400); x["code"] != "remote_file_url_blocked" {
			t.Fatal(x)
		}
		if x := client("POST", "remote-files/upload", obj{"url": "http://127.0.0.1/a"}, 400); x["code"] != "remote_file_url_blocked" {
			t.Fatal(x)
		}
		client("POST", "remote-files/upload", obj{}, 422)
	}
	h.token = ""
	h.web("POST", "remote-files/upload", obj{"url": "http://127.0.0.1/a"}, 401)
}
