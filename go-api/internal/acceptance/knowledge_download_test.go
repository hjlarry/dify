package acceptance_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

func TestKnowledgeSpaceDownload(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	const data = `"content"`
	sum := sha256.Sum256([]byte(data))
	digest := hex.EncodeToString(sum[:])
	var prefix atomic.Value
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/")
		if r.Method != "GET" || !ok || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		route, rest, _ := strings.Cut(path, "/")
		id, segment, _ := strings.Cut(rest, "/")
		rev := object{"contentHash": digest, "createdAt": at, "documentAssetId": id, "documentAssetVersion": 1, "documentId": id, "knowledgeSpaceId": remote, "mimeType": "text/plain", "revision": 1, "sizeBytes": len(data), "state": "active"}
		var out object
		switch {
		case route == "logical-documents":
			out = object{"createdAt": at, "updatedAt": at, "id": id, "knowledgeSpaceId": remote, "active": rev, "activeRevision": 1, "rowVersion": 1, "status": "ready", "title": "document", "userMetadata": object{}}
			if id == "failed" || id == "superseded" || id == "pending" {
				out["active"], out["activeRevision"], out["status"] = nil, nil, "failed"
				if id == "pending" {
					out["status"] = "pending"
				}
			}
		case route == "documents" && segment == "revisions":
			if r.URL.RawQuery != "limit=1" {
				t.Error(r.URL)
			}
			rev["state"] = id
			out = object{"data": []object{rev}}
		case route == "documents":
			out = object{"createdAt": at, "filename": "A 文档.txt", "id": id, "knowledgeSpaceId": remote, "metadata": object{}, "mimeType": "text/plain", "objectKey": prefix.Load().(string) + "body", "parserStatus": "parsed", "sha256": digest, "sizeBytes": len(data), "version": 1}
			switch id {
			case "moved":
				out["version"] = 2
			case "failed":
				out["filename"] = "../A 文档.txt"
			case "missing":
				out["objectKey"] = prefix.Load().(string) + "absent"
			case "foreign":
				out["objectKey"] = "foreign/spaces/" + remote + "/body"
			case "large":
				out["sizeBytes"] = 500 << 20
			case "corrupt":
				out["sha256"] = strings.Repeat("1", 64)
			case "truncated":
				out["sizeBytes"] = len(data) + 1
			}
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=service")
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	dir := d.Tenant + "/spaces/" + remote + "/"
	prefix.Store(dir)
	for _, root := range []string{dir, "foreign/spaces/" + remote + "/"} {
		d.service("", "PUT", "/inner/api/knowledge-fs/storage/object?key="+root+"body", "content", 200, map[string]string{"X-Inner-Api-Key": "service"})
	}
	base := "spaces/" + control + "/logical-documents/"
	batch := func(status int, ids ...string) ([]byte, http.Header) {
		t.Helper()
		return d.spaceHTTP("", "POST", base+"download-zip", object{"document_ids": ids}, "", status)
	}
	batch(400, "first", " first ")
	batch(400, "")
	if requests.Load() != 0 {
		t.Fatal("invalid archive request was forwarded")
	}
	raw, h := d.spaceHTTP("", "GET", base+"first/download", nil, "", 200)
	if string(raw) != data || h.Get("ETag") != `"`+digest+`"` || h.Get("Content-Disposition") != "attachment; filename*=UTF-8''A%20%E6%96%87%E6%A1%A3.txt" {
		t.Fatal(h)
	}
	for _, id := range []string{"pending", "superseded", "moved", "missing", "foreign", "corrupt", "truncated"} {
		row := d.spaceRequest("", "GET", base+id+"/download", nil, "", 404)
		if row["code"] != "not_found" && row["code"] != "knowledge_fs_resource_not_found" {
			t.Fatal(id, row)
		}
	}
	batch(404, "first", "missing")
	batch(413, "first", "large")
	raw, h = batch(200, " first ", "failed")
	zipFile, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(zipFile.File) != 2 || h.Get("Content-Disposition") != "attachment; filename=knowledge-documents.zip" {
		t.Fatal(err, h)
	}
	for i, name := range []string{"A 文档.txt", "A 文档 (1).txt"} {
		entry := zipFile.File[i]
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(got) != data || entry.Name != name {
			t.Fatal(entry.Name, err)
		}
	}
}
