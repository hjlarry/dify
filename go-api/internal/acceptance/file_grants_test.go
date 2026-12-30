package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeploymentFilesJourney(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin", "FILES_URL="+d.URL, "INTERNAL_FILES_URL=http://internal.test", "UPLOAD_IMAGE_FILE_SIZE_LIMIT=1")
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	const path = "/inner/api/enterprise/file-grants"
	const resolve = "/files/appdeploy/resolve"
	request := object{"tenant_id": d.Tenant, "app_id": app, "subject": "外部用户", "is_anonymous": true, "scopes": []string{"upload", "resolve", "produce"}, "ttl_seconds": 7200, "actor_key_digest": "never-in-grant"}
	mint := func(want int) object {
		t.Helper()
		data, headers := d.service("", "POST", path, request, want, map[string]string{"X-Inner-Api-Key": "admin"})
		var result object
		if err := json.Unmarshal(data, &result); err != nil || headers.Get("Cache-Control") != "no-store" {
			t.Fatal("invalid mint response", err)
		}
		return result
	}
	d.service("", "POST", path, request, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	request["ttl_seconds"] = 7201
	if mint(400)["code"] != "grant_ttl_too_long" {
		t.Fatal("session cap not enforced")
	}
	request["ttl_seconds"] = "3600"
	request["subject"] = " "
	if mint(400)["code"] != "invalid_subject" {
		t.Fatal("invalid subject")
	}
	request["subject"] = "外部用户"
	request["tenant_id"] = uuid.NewString()
	if mint(404)["code"] != "app_not_found" {
		t.Fatal("tenant mismatch")
	}
	request["tenant_id"] = d.Tenant
	request["scopes"] = []string{"upload"}
	uploadOnly := mint(200)["grant"].(string)
	if d.json(uploadOnly, "POST", resolve, object{}, 403)["code"] != "grant_scope_denied" {
		t.Fatal("wrong scope")
	}
	if d.json("invalid", "POST", resolve, object{}, 401)["code"] != "grant_invalid" {
		t.Fatal("invalid token")
	}
	request["scopes"] = []string{"upload", "resolve", "produce"}
	result := mint(200)
	limits := result["limits"].(map[string]any)
	if len(limits) != 6 || limits["image_file_size_limit"] != float64(1) || len(result["files"].([]any)) != 0 || len(result["optional_files"].([]any)) != 0 {
		t.Fatal("wrong limits or missing empty arrays")
	}
	token := result["grant"].(string)
	var user string
	if err := db.QueryRow(ctx, `SELECT id::text FROM end_users WHERE app_id=$1 AND type='app-deploy' AND is_anonymous AND external_user_id='外部用户'`, app).Scan(&user); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO upload_files(id,tenant_id,created_by,created_by_role,storage_type,key,name,size,extension,mime_type)
 VALUES($1,$2,$3,'end_user','local',$4,'doc.txt',5,'txt','text/plain')`, id, d.Tenant, user, "upload_files/"+d.Tenant+"/"+id+".txt")
	objects := blob.Local{Root: d.dir + "/storage"}
	if err := objects.Create(ctx, "upload_files/"+d.Tenant+"/"+id+".txt", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	ref := object{"id": id, "kind": "upload"}
	request["file_ids"] = []object{ref}
	request["optional_file_ids"] = []object{ref}
	result = mint(200)
	if result["files"].([]any)[0].(map[string]any)["id"] != id || result["optional_files"].([]any)[0].(map[string]any)["ok"] != true {
		t.Fatal("owned file missing")
	}
	request["subject"] = "other"
	if mint(404)["code"] != "file_not_found" {
		t.Fatal("required foreign file accepted")
	}
	delete(request, "file_ids")
	other := mint(200)
	foreign := other["optional_files"].([]any)[0].(map[string]any)
	if foreign["ok"] != false || foreign["kind"] != nil || foreign["error"] != "not_found" || foreign["url"] != nil || foreign["name"] != nil {
		t.Fatal("foreign metadata exposed")
	}
	stop()
	d.start("api")
	refs := object{"files": []object{ref, {"id": uuid.NewString(), "kind": "tool"}, ref}}
	items := d.json(token, "POST", resolve, refs, 200)["files"].([]any)
	owned := items[0].(map[string]any)
	if len(items) != 3 || owned["ok"] != true || !strings.HasPrefix(owned["internal_url"].(string), "http://internal.test/files/appdeploy/") || owned["url"] == items[2].(map[string]any)["url"] || items[1].(map[string]any)["ok"] != false {
		t.Fatal("bad resolution")
	}
	if d.json(other["grant"].(string), "POST", resolve, refs, 200)["files"].([]any)[0].(map[string]any)["ok"] != false {
		t.Fatal("foreign reference allowed")
	}
	if d.json(token, "POST", resolve, object{"files": []object{{"id": id, "kind": "other"}}}, 400)["code"] != "invalid_request" {
		t.Fatal("invalid kind")
	}
	link := strings.TrimPrefix(owned["url"].(string), d.URL)
	b, h := d.service("", "GET", link, nil, 200)
	if string(b) != "hello" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment; filename*=UTF-8''doc.txt" || h.Get("Content-Length") != "5" {
		t.Fatal("unsafe file response", h)
	}
	d.service("", "GET", strings.Replace(link, id, uuid.NewString(), 1), nil, 404)
	d.service("", "GET", "/files/appdeploy/"+id+"/content?token="+token, nil, 401)
	_, contentToken, _ := strings.Cut(link, "?token=")
	d.service(contentToken, "POST", resolve, refs, 401)
	pgtest.Exec(t, db, "UPDATE upload_files SET mime_type=' IMAGE/PNG ; charset=UTF-8' WHERE id=$1", id)
	b, h = d.service("", "HEAD", link, nil, 200)
	if len(b) != 0 || h.Get("Content-Type") != "image/png" || h.Get("Content-Disposition") != "" || h.Get("Content-Length") != "5" {
		t.Fatal(h)
	}
	pgtest.Exec(t, db, "UPDATE upload_files SET mime_type='image/svg+xml', name='图 1.svg' WHERE id=$1", id)
	_, h = d.service("", "GET", link, nil, 200)
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment; filename*=UTF-8''%E5%9B%BE%201.svg" {
		t.Fatal(h)
	}
	const remote = "/files/appdeploy/remote-upload"
	if d.json(token, "POST", remote, object{"url": "file:///local"}, 400)["code"] != "invalid_request" {
		t.Fatal("remote scheme")
	}
	if d.json(uploadOnly, "POST", remote, object{"url": d.URL + "/health"}, 400)["code"] != "remote_file_upload_error" {
		t.Fatal("private address")
	}
	testDeploymentUploads(t, d, token, uploadOnly, other["grant"].(string), resolve)
	pgtest.Exec(t, db, "DELETE FROM end_users WHERE id=$1", user)
	if d.json(token, "POST", remote, object{"url": d.URL + "/health"}, 404)["code"] != "file_not_found" {
		t.Fatal("remote owner")
	}
	d.sendParts(token, "/files/appdeploy/upload", 404, uploadPart{"file", "deleted.png", "test"})
	d.sendParts(token, "/files/appdeploy/produced", 404, uploadPart{"file", "deleted.png", "test"})
	if d.json(token, "POST", resolve, refs, 404)["code"] != "file_not_found" {
		t.Fatal("deleted subject allowed")
	}
}

func testDeploymentUploads(t *testing.T, d *deployment, token, uploadOnly, other, resolve string) {
	const base = "/files/appdeploy/"
	part := uploadPart{"file", "test.png", "data"}
	d.sendParts(uploadOnly, base+"produced", 403, part)
	d.sendParts(uploadOnly, base+"upload", 400, uploadPart{"note", "", "empty"})
	d.sendParts(uploadOnly, base+"upload", 400, part, uploadPart{"other", "x.txt", "test"})
	for route, kind := range map[string]string{"upload": "upload", "produced": "tool"} {
		file := uploadPart{"file", "photo.png", strings.Repeat("a", 1<<20)}
		raw, _ := d.sendParts(token, base+route, 201, file)
		var got object
		if err := json.Unmarshal(raw, &got); err != nil || got["name"] != file.name || got["size"] != float64(len(file.content)) {
			t.Fatal("bad upload metadata", err)
		}
		var link string
		if kind == "tool" {
			link = got["url"].(string)
			if !strings.HasPrefix(got["internal_url"].(string), "http://internal.test/files/") {
				t.Fatal("missing internal URL")
			}
		} else {
			link = got["source_url"].(string)
		}
		data, _ := d.service("", "GET", strings.TrimPrefix(link, d.URL), nil, 200)
		if string(data) != file.content {
			t.Fatal("content mismatch", kind)
		}
		check := func(key string, want bool) {
			t.Helper()
			refs := object{"files": []object{{"id": got["id"], "kind": kind}}}
			item := d.json(key, "POST", resolve, refs, 200)["files"].([]any)[0].(map[string]any)
			if item["ok"] != want || want && item["extension"] != "png" {
				t.Fatal("file ownership mismatch", kind)
			}
		}
		check(token, true)
		check(other, false)
		file.content += "a"
		d.sendParts(token, base+route, 413, file)
	}
}
