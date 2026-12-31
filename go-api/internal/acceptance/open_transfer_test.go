package acceptance_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type uploadPart struct{ field, name, content string }

func (d *deployment) sendParts(key, path string, want int, parts ...uploadPart) ([]byte, http.Header) {
	d.T.Helper()
	var data bytes.Buffer
	form := multipart.NewWriter(&data)
	for _, p := range parts {
		if p.name == "" {
			if err := form.WriteField(p.field, p.content); err != nil {
				d.T.Fatal(err)
			}
			continue
		}
		file, err := form.CreateFormFile(p.field, p.name)
		if err != nil {
			d.T.Fatal(err)
		}
		if _, err = io.WriteString(file, p.content); err != nil {
			d.T.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		d.T.Fatal(err)
	}
	req, err := http.NewRequestWithContext(d.T.Context(), "POST", d.URL+path, &data)
	if err != nil {
		d.T.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	c := &http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	res, err := c.Do(req)
	if err != nil {
		d.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		d.T.Fatalf("POST %s status %d, want %d: %s %v", req.URL.Path, res.StatusCode, want, b, err)
	}
	return b, res.Header
}

func (d *deployment) partsJSON(key, path string, want int, parts ...uploadPart) object {
	d.T.Helper()
	b, _ := d.sendParts(key, path, want, parts...)
	var doc object
	if err := json.Unmarshal(b, &doc); err != nil {
		d.T.Fatal(err)
	}
	return doc
}

const openTransfers = openPrefix + "/transfers"

func TestOpenTransfers(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "FILE_TRANSFER_MAX_BYTES=128", "FILE_TRANSFER_MAX_PER_OWNER=2")
	stop := d.start("api")
	d.Login()
	_, pat := d.personal("")
	d.json("", "POST", openTransfers, object{}, 401)
	d.json(pat, "POST", openTransfers, object{"folder": nil}, 422)
	d.json(pat, "POST", openTransfers, object{"unexpected": true}, 422)
	create := func(folder bool) (string, string) {
		ticket := d.json(pat, "POST", openTransfers, object{"folder": folder}, 201)
		id := ticket["id"].(string)
		link := ticket["upload_url"].(string)
		commands := ticket["upload_commands"].(object)
		if uuid.Validate(id) != nil || !strings.HasPrefix(link, d.URL+openTransfers+"/"+id+"?token=") || ticket["max_bytes"] != float64(128) || ticket["app_file_max_bytes"].(object)["video"] != float64(128) || ticket["upload_before"] == ticket["expires_at"] || !strings.Contains(commands["sh"].(string), link) || strings.Contains(commands["powershell"].(string), "Compress-Archive") != folder {
			t.Fatal("invalid upload ticket")
		}
		return id, strings.TrimPrefix(link, d.URL)
	}
	id, path := create(false)
	part := uploadPart{"file", "report.txt", "hello"}
	d.partsJSON("", path+"invalid", 404, part)
	d.json("", "GET", path, nil, 404)
	d.partsJSON("", path, 400, part, part)
	d.partsJSON("", path, 400, uploadPart{"data", "", "hello"})
	d.partsJSON("", path, 413, uploadPart{"data", "tag.txt", strings.Repeat("x", 129)})
	file := d.partsJSON("", path, 200, part)
	if file["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte("hello"))) || file["id"] != id || file["name"] != "report.txt" || file["size"] != float64(5) {
		t.Fatal(file)
	}
	stop()
	stop = d.start("api")
	d.partsJSON("", path, 200, part)
	d.partsJSON("", path, 409, uploadPart{"data", "a", "changed"})
	pgtest.Exec(t, db, `UPDATE file_transfers SET created_at=now()-interval '6 minutes' WHERE id=$1`, id)
	d.partsJSON("", path, 410, part)
	_, zip := create(true)
	d.partsJSON("", zip, 400, part)
	create(false)
	d.partsJSON("", path, 404, part)
	if _, err := os.Stat(d.dir + "/storage/file_transfers/" + id); !os.IsNotExist(err) {
		t.Fatal("evicted object remains", err)
	}

	// Existing outgoing transfers created by the Python application can be downloaded.
	outgoing, token := uuid.NewString(), uuid.NewString()
	content := "result"
	pgtest.Exec(t, db, `INSERT INTO file_transfers(id,owner_id,token_digest,direction,folder,expires_at,received_at,name,size,sha256)
 VALUES($1,$2,$3,'out',false,now()+interval '5 minutes',now(),'result 文.txt',$4,$5)`, outgoing, d.Account, fmt.Sprintf("%x", sha256.Sum256([]byte(token))), len(content), fmt.Sprintf("%x", sha256.Sum256([]byte(content))))
	if err := os.WriteFile(d.dir+"/storage/file_transfers/"+outgoing, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	download := openTransfers + "/" + outgoing + "?token=" + token
	b, headers := d.service("", "GET", download, nil, 200)
	if string(b) != content || headers.Get("Content-Type") != "application/octet-stream" || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Content-Disposition") != "attachment; filename*=UTF-8''result%20%E6%96%87.txt" {
		t.Fatal(headers)
	}
	d.partsJSON("", download, 404, part)
	pgtest.Exec(t, db, "UPDATE file_transfers SET expires_at=now() WHERE id=$1", outgoing)
	worker := d.start("worker")
	d.await("expired transfer cleanup", func() bool {
		_, err := os.Stat(d.dir + "/storage/file_transfers/" + outgoing)
		return os.IsNotExist(err)
	})
	worker()
	stop()
	d.env = append(d.env, "OPENAPI_MCP_ENABLED=false")
	d.start("api")
	for _, res := range []object{d.json(pat, "POST", openTransfers, object{}, 503), d.json("", "GET", download, nil, 503), d.partsJSON("", path, 503, part)} {
		if res["code"] != "file_transfers_disabled" || res["hint"] == nil {
			t.Fatal(res)
		}
	}
}

func (d *deployment) transferFile(key string, part uploadPart) string {
	d.T.Helper()
	ticket := d.json(key, "POST", openTransfers, object{}, 201)
	path := strings.TrimPrefix(ticket["upload_url"].(string), d.URL)
	received := d.partsJSON("", path, 200, part)
	if received["id"] != ticket["id"] {
		d.T.Fatal("wrong transfer id")
	}
	return ticket["id"].(string)
}

func TestOpenAppFile(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	_, key := d.personal(app)
	path := openPrefix + "/apps/" + app + "/files"
	resource := d.JSON("POST", "resource-access-tokens", object{"name": "Bound", "resources": []object{{"type": "app", "id": app}}}, 201)["token"].(string)
	d.json(resource, "POST", path, object{}, 403)
	d.json(d.settingsToken(), "POST", path, object{}, 403)
	if res := d.json(key, "POST", path, object{}, 422); len(res["details"].([]any)) != 1 {
		t.Fatal(res)
	}
	d.json(key, "POST", path, object{"file": nil}, 422)
	d.partsJSON(key, path, 422, uploadPart{"file[]", "bad.txt", "data"})
	d.partsJSON(key, path, 422, uploadPart{"file", "", "123"})
	item := uploadPart{"file", "report.txt", "hello"}
	id := d.transferFile(key, item)
	foreign := d.transferFile(resource, item)
	if err := d.json(key, "POST", path, object{"file": foreign}, 400); err["code"] != "upload_not_found" {
		t.Fatal(err)
	}
	_, second := d.personal(app)
	for _, response := range []object{
		d.partsJSON(key, path, 201, item, uploadPart{"extra", "", "true"}),
		d.json(second, "POST", path, object{"file": id}, 201),
	} {
		if response["created_by"] != d.Account || response["tenant_id"] != d.Tenant || response["size"] != float64(5) || response["name"] != "report.txt" || response["extension"] != "txt" {
			t.Fatal(response)
		}
		preview := response["source_url"].(string)
		if !strings.HasPrefix(preview, d.URL+"/files/"+response["id"].(string)+"/file-preview?") {
			t.Fatal("missing signed preview")
		}
		body, _ := d.service("", "GET", strings.TrimPrefix(preview, d.URL), nil, 200)
		if string(body) != "hello" {
			t.Fatal("wrong uploaded content")
		}
	}
}
