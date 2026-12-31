package knowledge_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeSpaceQueryImage(t *testing.T) {
	c := setup(t)
	transport.API{Service: c.svc}.RegisterSpaceCallbacks(c.Mux, "storage-test")
	data := "\x89PNG\r\n\x1a\ncontent"
	files := c.svc.Files
	u, err := files.Save(t.Context(), domain.Scope{Tenant: c.Tenant, Account: c.Account}, domain.FileInput{Name: "image.png", Media: "image/png", Data: []byte(data)}, false)
	if err != nil {
		t.Fatal(err)
	}
	id := u.ID
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, c.Storage.PG, q, args...) }
	caller := domain.Caller{Tenant: c.Tenant, App: uuid.NewString(), User: c.Account, Role: "account"}
	owner, app := "dify-account:"+c.Account, "dify-app:"+caller.App
	issue := func(tool bool) string {
		t.Helper()
		ref, err := files.GrantQueryImage(caller, u, tool, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return ref.Grant
	}
	read := func(key, subject, grant, suffix, expected string, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+"/inner/api/knowledge-fs/query-image?tenant_id="+c.Tenant+"&subjectId="+url.QueryEscape(subject)+"&uploadFileId="+id+suffix, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Inner-Api-Key", key)
		if grant != "-" {
			req.Header.Set("X-Knowledge-FS-Query-Image-Grant", grant)
		}
		r, err := c.Client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, err := io.ReadAll(r.Body)
		if err != nil || r.StatusCode != status {
			t.Fatal(r.StatusCode, status, err, string(b))
		}
		if status != 200 {
			if strings.Contains(string(b), data) || expected != "" && !strings.Contains(string(b), expected) {
				t.Fatal("invalid refusal", string(b))
			}
			return
		}
		sum := sha256.Sum256([]byte(expected))
		if string(b) != expected || r.Header.Get("X-Query-Image-Sha256") != hex.EncodeToString(sum[:]) || r.Header.Get("Content-Type") != "image/png" || r.Header.Get("X-Query-Image-Upload-File-Id") != id || r.ContentLength != int64(len(b)) {
			t.Fatal("incorrect image")
		}
	}
	const key = "storage-test"
	grant := issue(false)
	read("", owner, "-", "", "", 404)
	read(key, owner, "-", "&tenantId="+c.Tenant, "invalid_request", 400)
	read(key, owner, "-", "", data, 200)
	read(key, owner, "", "", "grant_invalid", 400)
	read(key, uuid.NewString(), "-", "", "not_found", 404)
	read(key, app, "-", "", "not_found", 404)
	read(key, app, grant, "", data, 200)
	read(key, owner, grant, "", "grant_invalid", 400)
	read(key, app, grant+"a", "", "grant_invalid", 400)
	toolKey := "tools/" + c.Tenant + "/for-query.png"
	toolData := strings.Replace(data, "content", "example", 1)
	if err = files.Objects.Create(t.Context(), toolKey, []byte(toolData)); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size)VALUES($1,$2,$3,$4,'image/png','for-query.png',$5)`, id, c.Account, c.Tenant, toolKey, len(toolData))
	read(key, app, issue(true), "", toolData, 200)
	read(key, app, grant, "", data, 200)
	exec(`UPDATE upload_files SET mime_type='image/gif' WHERE id=$1`, id)
	read(key, app, grant, "", "mime_mismatch", 400)
	exec(`UPDATE upload_files SET mime_type='image/png',size=size-1 WHERE id=$1`, id)
	read(key, app, grant, "", "size_invalid", 400)
	token := uuid.NewString()
	exec(`INSERT INTO api_tokens(id,tenant_id,type,token) VALUES($1,$2,'dataset','space-actor')`, token, c.Tenant)
	exec(`UPDATE upload_files SET created_by_role='dataset_api_key',created_by=$2,size=size+1 WHERE id=$1`, id, token)
	read(key, "dify-dataset-api-key:"+token, "-", "", data, 200)
	exec(`DELETE FROM api_tokens WHERE id=$1`, token)
	read(key, "dify-dataset-api-key:"+token, "-", "", "not_found", 404)
}
