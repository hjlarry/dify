package knowledge_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func form(t *testing.T, name, content string, fields map[string]string) (string, *bytes.Buffer) {
	t.Helper()
	b := new(bytes.Buffer)
	w := multipart.NewWriter(b)
	if name != "" {
		f, err := w.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, content); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), b
}
func upload(t *testing.T, c *fixture, name, text string) string {
	t.Helper()
	media, b := form(t, name, text, map[string]string{"source": "datasets"})
	data := c.Do("POST", "/console/api/files/upload", media, b, 201)
	var out object
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out["id"].(string)
}

func TestConsoleKnowledgeFileDelivery(t *testing.T) {
	t.Setenv("FILES_URL", "")
	t.Setenv("UPLOAD_FILE_SIZE_LIMIT", "1")
	t.Setenv("UPLOAD_FILE_EXTENSION_BLACKLIST", " .EXE, xls ")
	c := setup(t)
	ctx := t.Context()
	if out := c.JSON("GET", "files/upload", nil, 200); out["file_size_limit"] != 1.0 {
		t.Fatal(out)
	}
	for name, want := range map[string]int{"": 400, "../name.txt": 400, "name.XLS": 400, "image.png": 415, "bad.exe": 400, "large.txt": 413} {
		content := "bad"
		if want == 413 {
			content = strings.Repeat("x", (1<<20)+1)
		}
		media, b := form(t, name, content, nil)
		c.Do("POST", "/console/api/files/upload?source=datasets", media, b, want)
	}
	content := strings.Repeat("知", 3001)
	id := upload(t, c, "知识.TXT", content)
	if result := c.JSON("GET", "files/"+id+"/preview", nil, 200); result["content"] != strings.Repeat("知", 3000) {
		t.Fatal("preview truncated incorrectly")
	}
	files := c.svc.Files
	file, err := files.Store.Upload(ctx, c.Tenant, id)
	if err != nil || file.Used || len(file.Digest) != 64 || file.Size != int64(len(content)) || file.Extension != "txt" {
		t.Fatal(file, err)
	}
	if _, err = files.Store.Upload(ctx, uuid.NewString(), id); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	uri, err := files.URL(id, "file", true)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.URL+uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(data) != content || res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), url.PathEscape("知识.TXT")) {
		t.Fatal(res.Status, err)
	}
	c.Do("GET", strings.Replace(uri, "file-preview", "image-preview", 1), "", nil, 404)
	c.Do("GET", strings.Replace(uri, id, uuid.NewString(), 1), "", nil, 404)
	c.Do("GET", strings.Replace(uri, "sign=", "sign=bad", 1), "", nil, 404)
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO documents(tenant_id,dataset_id,position,data_source_type,data_source_info,batch,name,created_from,created_by) VALUES($1,uuid_generate_v4(),1,'upload_file',$2,'1','doc','api',$3)", c.Tenant, `{"upload_file_id":"`+id+`"}`, c.Account)
	if err = files.Discard(ctx, file); err != nil {
		t.Fatal(err)
	}
	if _, err = files.Bytes(ctx, file); err != nil {
		t.Fatal("discarded owned upload", err)
	}
	input := domain.FileInput{Name: "text", Data: []byte("text"), Text: true}
	orphan, err := files.Save(ctx, domain.Scope{Tenant: c.Tenant, Account: c.Account}, input, true)
	if err != nil || !orphan.Used || orphan.Digest != "" {
		t.Fatal(orphan, err)
	}
	if err = files.Discard(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	if _, err = files.Store.Upload(ctx, c.Tenant, orphan.ID); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	if _, err = files.Bytes(ctx, orphan); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
}
