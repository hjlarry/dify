package acceptance_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestStorageMigrationCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const command = "migrate-oss"
	const sourceKey = "upload_files/sub/a.bin"
	const remoteKey = "upload_files/remote.bin"
	const concurrentKey = "upload_files/raced.bin"
	const wrongKey = "upload_files/wrong.bin"
	const sharedKey = "upload_files/already.bin"
	const private = "privkeys/test/private.pem"
	dir := filepath.Join(d.dir, "storage")
	store := blob.Local{Root: dir}
	data := map[string][]byte{
		sourceKey:      bytes.Repeat([]byte("payload"), 163840),
		concurrentKey:  []byte("source"),
		wrongKey:       []byte("bad"),
		sharedKey:      []byte("new"),
		private:        []byte(uuid.NewString()),
		"tools/empty":  {},
		"misc/outside": []byte("outside"),
	}
	tenant := uuid.NewString()
	for key, body := range data {
		if err := store.Create(ctx, key, body); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(key, "upload_files/") {
			d.legacyUpload(tenant, key)
		}
	}
	remoteID := d.legacyUpload(tenant, remoteKey)
	pgtest.Exec(t, db, `UPDATE upload_files SET storage_type='opendal' WHERE id=$1`, remoteID)
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM upload_files WHERE storage_type='s3'`).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	d.operatorCommand(false, "", command, "-f")
	var mu sync.Mutex
	target := map[string][]byte{sharedKey: []byte("old")}
	var writes, overwrites int
	corrupt := true
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned request")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/source" || r.URL.Path == "/source/" {
			if r.Method != "GET" || r.URL.Query().Get("prefix") != "root/upload_files/" {
				t.Error("unexpected remote listing", r.URL.Path)
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>root/%s</Key><Size>6</Size></Contents></ListBucketResult>", remoteKey)
			return
		}
		if r.URL.Path == "/source/root/"+remoteKey && r.Method == "GET" {
			_, _ = io.WriteString(w, "remote")
			return
		}
		key, ok := strings.CutPrefix(r.URL.Path, "/target/")
		if !ok {
			t.Error("unexpected bucket", r.URL.Path)
			w.WriteHeader(403)
			return
		}
		existing, exists := target[key]
		switch r.Method {
		case "HEAD", "GET":
			if !exists {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(existing)))
			if r.Method == "GET" {
				_, _ = w.Write(existing)
			}
		case "PUT":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if r.Header.Get("If-None-Match") == "*" {
				if key == concurrentKey {
					target[key] = []byte("competing writer")
					w.WriteHeader(412)
					return
				}
				if exists {
					t.Error("duplicate create")
					w.WriteHeader(412)
					return
				}
			} else {
				overwrites++
			}
			writes++
			if corrupt && key == wrongKey {
				body = []byte("BAD")
			}
			target[key] = body
		default:
			t.Error("unexpected storage operation", r.Method)
			w.WriteHeader(403)
		}
	}))
	defer handler.Close()
	secret := uuid.NewString()
	d.env = append(d.env, "STORAGE_TYPE=s3", "S3_ENDPOINT="+handler.URL, "S3_BUCKET_NAME=target", "S3_REGION=us-east-1", "S3_ACCESS_KEY=fixture", "S3_SECRET_KEY="+secret, "S3_ADDRESS_STYLE=path")
	d.operatorCommand(false, "", command, "--path", "../private", "-f")
	d.operatorCommand(false, "n\n", command)
	out := d.run("worker", command, "--source=LOCAL", "--dry-run")
	if !strings.Contains(out, `"total":6,"copied":5,"skipped":1,"failed":0`) {
		t.Fatal(out)
	}
	count(0)
	mu.Lock()
	if writes != 0 {
		t.Error("previews wrote objects")
	}
	mu.Unlock()
	out = d.operatorCommand(false, "", command, "--source", "local", "--force")
	if !strings.Contains(out, `"total":6,"copied":3,"skipped":2,"failed":1`) || !strings.Contains(out, wrongKey) || strings.Contains(out, secret) || strings.Contains(out, string(data[private])) {
		t.Fatal("unexpected migration result")
	}
	count(1)
	mu.Lock()
	if writes != 4 || overwrites != 0 || string(target[sharedKey]) != "old" || string(target[concurrentKey]) != "competing writer" || !bytes.Equal(target[private], data[private]) || !bytes.Equal(target[sourceKey], data[sourceKey]) || target["misc/outside"] != nil {
		t.Error("migration content or write policy")
	}
	corrupt = false
	mu.Unlock()
	out = d.run("worker", command, "--source", "local", "-f", "--overwrite", "--path", "upload_files/sub", "--path", "upload_files", "--no-update-db")
	if !strings.Contains(out, `"total":4,"copied":4`) {
		t.Fatal(out)
	}
	count(1)
	out = d.operatorCommand(true, "y\n", command, "--source", "local", "--overwrite", "--path", "upload_files", "--update-db")
	if !strings.Contains(out, `"updated":3`) {
		t.Fatal(out)
	}
	count(4)
	d.env = append(d.env, "OPENDAL_SCHEME=s3", "OPENDAL_S3_ROOT=/root/", "OPENDAL_S3_BUCKET=source", "OPENDAL_S3_ENDPOINT="+handler.URL, "OPENDAL_S3_REGION=us-east-1", "OPENDAL_S3_ACCESS_KEY_ID=fixture", "OPENDAL_S3_SECRET_ACCESS_KEY="+secret)
	d.run("worker", command, "-f", "--path", "upload_files")
	count(5)
	const extra = "upload_files/extra.bin"
	d.legacyUpload(tenant, extra)
	if err := store.Create(ctx, extra, []byte("extra")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	corrupt = true
	mu.Unlock()
	for i, answer := range []string{"n", "y"} {
		out = d.operatorCommand(false, "y\n"+answer+"\n", command, "--source=local", "--path", "upload_files", "--overwrite")
		if !strings.Contains(out, "Some objects failed.") {
			t.Fatal("missing partial copy prompt")
		}
		count(5 + i)
	}
	mu.Lock()
	defer mu.Unlock()
	if string(target[remoteKey]) != "remote" || overwrites != 18 {
		t.Fatal("unexpected remote copy", overwrites)
	}
	for name, want := range data {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(body, want) {
			t.Fatal("changed source", name, err)
		}
	}
}
