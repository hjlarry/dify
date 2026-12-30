package acceptance_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeStagedFiles(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.enableLifecycle()
	d.env = append(d.env, "UPLOAD_FILE_SIZE_LIMIT=1")
	d.start("api")
	d.Login()
	const root = "knowledge-fs/uploads"
	if bad := d.consoleArchive(root, "bad.svg", []byte("body"), 422); bad["code"] != "unprocessable_entity" {
		t.Fatal(bad)
	}
	d.consoleArchive(root, "bad.md", nil, 422)
	d.consoleArchive(root, "large.md", make([]byte, 1<<20+1), 413)
	d.spaceHTTP("", "DELETE", "uploads/"+uuid.NewString(), nil, "", 404)
	stage := func() (string, string) {
		t.Helper()
		got := d.consoleArchive(root, "Notes.Md", []byte("body"), 201)
		if got["status"] != "uploaded" || got["file_name"] != "Notes.Md" || got["size_bytes"] != 4.0 || got["content_type"] != "text/markdown" || len(got) != 6 {
			t.Fatal(got)
		}
		if expires, err := time.Parse("2006-01-02T15:04:05.000000", got["expires_at"].(string)); err != nil || time.Until(expires) < 23*time.Hour {
			t.Fatal(expires, err)
		}
		var key, digest string
		id := got["id"].(string)
		err := db.QueryRow(t.Context(), "SELECT f.key,s.checksum_sha256_base64 FROM knowledge_fs_staged_uploads s JOIN upload_files f ON f.id=s.upload_file_id AND f.tenant_id=s.tenant_id AND f.created_by=s.account_id WHERE s.id=$1 AND NOT f.used", id).Scan(&key, &digest)
		if err != nil || digest != "Iw2DWNyOiJC0xY3utikS7i8gNXrpKlzIYbmOaP4xrLU=" || !strings.HasPrefix(key, "upload_files/") {
			t.Fatal(key, digest, err)
		}
		path := filepath.Join(d.dir, "storage", key)
		if b, err := os.ReadFile(path); err != nil || string(b) != "body" {
			t.Fatal(string(b), err)
		}
		return id, path
	}
	id, path := stage()
	for range 2 {
		d.spaceHTTP("", "DELETE", "uploads/"+id, nil, "", 204)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	failed, blocked := stage()
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	obstacle := filepath.Join(blocked, "block")
	if err := os.WriteFile(obstacle, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	d.spaceHTTP("", "DELETE", "uploads/"+failed, nil, "", 204)
	var pending string
	if err := db.QueryRow(t.Context(), "SELECT last_error_code FROM knowledge_fs_staged_uploads WHERE id=$1 AND status='aborted'", failed).Scan(&pending); err != nil || pending != "file_release_pending" {
		t.Fatal(pending, err)
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	expired, stale := stage()
	_, fresh := stage()
	pgtest.Exec(t, db, "UPDATE knowledge_fs_staged_uploads SET expires_at=now()-interval '1 hour' WHERE id=$1", expired)
	stop := d.start("worker")
	defer stop()
	d.await("retry failed delete and remove expired stage", func() bool {
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM knowledge_fs_staged_uploads WHERE status IN ('expired','aborted') AND last_error_code IS NULL").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count == 3
	})
	for _, path := range []string{blocked, stale} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(fresh); err != nil || string(b) != "body" {
		t.Fatal(err)
	}
}
