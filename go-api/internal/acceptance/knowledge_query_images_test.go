package acceptance_test

import (
	"bytes"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
)

func (d *deployment) queryImageUpload(key, endpoint, name, media string, data []byte, want int) object {
	t := d.T
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": name})}, "Content-Type": {media}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", d.URL+endpoint, &b)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out object
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != want {
		t.Fatal("query-image", res.StatusCode, want, out, err)
	}
	return out
}

func TestKnowledgeQueryImageUpload(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=callback")
	stop := d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control

	d.JSON("PUT", root+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": false}, 200)
	datasetKey := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	v1 := "/v1/" + root

	target := v1 + "/query-images"
	second := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	actor := func(key string) string {
		var id string
		if err := db.QueryRow(t.Context(), `SELECT id::text FROM api_tokens WHERE token=$1`, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, other := actor(datasetKey), actor(second)
	png := []byte("\x89PNG\r\n\x1a\nfile")
	d.json(datasetKey, "POST", target, nil, 400)
	d.queryImageUpload("", target, "a.png", "image/png", png, 401)
	for _, c := range []struct {
		name, media string
		body        []byte
		status      int
		code        string
	}{
		{"../x", "image/png", png, 422, "invalid_filename"}, {strings.Repeat("图", 201), "image/png", png, 422, "invalid_filename"},
		{"a", "image/bmp", png, 422, "QUERY_IMAGE_MIME_UNSUPPORTED"}, {"a", "image/png", nil, 422, "QUERY_IMAGE_EMPTY"},
		{"a", "image/png", []byte("html"), 422, "QUERY_IMAGE_CONTENT_UNSUPPORTED"}, {"a", "image/gif", png, 422, "QUERY_IMAGE_MIME_MISMATCH"},
		{"a", "image/png", make([]byte, (10<<20)+1), 413, "QUERY_IMAGE_TOO_LARGE"},
	} {
		out := d.queryImageUpload(datasetKey, target, c.name, c.media, c.body, c.status)
		if out["violations"].([]any)[0].(object)["type"] != c.code {
			t.Fatal(c.code, out)
		}
	}
	got := d.queryImageUpload(datasetKey, target, "", "image/PNG; charset=utf-8", png, 201)
	file := got["upload_file_id"].(string)
	if len(got) != 3 || got["mime_type"] != "image/png" || got["byte_size"] != float64(len(png)) {
		t.Fatal(got)
	}
	var n int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM upload_files WHERE id=$1 AND tenant_id=$2 AND created_by=$3 AND created_by_role='dataset_api_key'
 AND NOT used AND name='query-image' AND extension='png' AND length(hash)=64`, file, d.Tenant, first).Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	stop()
	d.start("api")
	read := func(id string, status int) {
		t.Helper()
		path := "/inner/api/knowledge-fs/query-image?tenantId=" + d.Tenant + "&uploadFileId=" + file + "&subjectId=dify-dataset-api-key:" + id
		body, h := d.service("", "GET", path, nil, status, map[string]string{"X-Inner-Api-Key": "callback"})
		if status == 200 && (!bytes.Equal(body, png) || h.Get("Content-Type") != "image/png") {
			t.Fatal(h)
		}
	}
	read(other, 404)
	read(first, 200)
	pgtest.Exec(t, db, `DELETE FROM api_tokens WHERE id=$1`, first)
	read(first, 404)
	d.queryImageUpload(datasetKey, target, "two", "image/png", png, 401)
}

// spec: knowledge-retrieval/nothing-to-ask
// spec: knowledge-retrieval/pick-an-unsupported-or-oversized-file
// spec: knowledge-retrieval/reference-another-user-s-upload-through-the-api
func TestConsoleQueryAdmission(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("admission should not run a query", r.URL.Path)
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	control := uuid.NewString()
	d.seedSpace(db, control, uuid.NewString())
	d.cutoverSpaces(db)

	image := func(actor, media string, size int) object {
		t.Helper()
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO upload_files(id,tenant_id,created_by_role,created_by,storage_type,key,name,size,extension,mime_type)
 VALUES($1,$2,'account',$3,'local',$4,'pic',$5,'png',$6)`, id, d.Tenant, actor, "images/"+id, size, media)
		return object{"uploadFileId": id}
	}
	admit := func(status int, refs ...any) object {
		t.Helper()
		return d.spaceRequest("", "POST", "spaces/"+control+"/queries/admission", object{
			"query": "   ", "queryImages": refs,
		}, "", status)
	}
	ok := image(d.Account, "image/png", 1024)
	admit(400, []any{}...)
	admit(404, image(uuid.NewString(), "image/png", 1024))
	admit(404, object{"uploadFileId": uuid.NewString()})
	admit(400, image(d.Account, "application/pdf", 1024))
	admit(413, image(d.Account, "image/png", 12<<20))
	admit(400, ok, ok)
	var many []any
	for range 4 {
		many = append(many, image(d.Account, "image/jpeg", 9<<20))
	}
	admit(413, many...)
	admit(400, append(many, ok)...)
	var marked int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM upload_files WHERE used").Scan(&marked); err != nil || marked != 0 {
		t.Fatal("rejected images were marked as used", marked, err)
	}
	if result := admit(200, ok); result["operation_id"] != "createQuery" {
		t.Fatal("valid image-only query was not admitted")
	}
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM upload_files WHERE used AND used_by=created_by AND used_at IS NOT NULL AND id=$1", ok["uploadFileId"]).Scan(&marked); err != nil || marked != 1 {
		t.Fatal("admitted image was not marked as used", marked, err)
	}
}
