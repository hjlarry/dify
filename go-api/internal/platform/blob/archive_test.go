package blob_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type partialFile struct{ *bytes.Reader }

func (f partialFile) Read(p []byte) (int, error) {
	n, _ := f.Reader.Read(p)
	return n, io.ErrUnexpectedEOF
}

func TestFilePublication(t *testing.T) {
	ctx := t.Context()
	s := blob.Local{Root: t.TempDir()}
	key := "uploads/export.csv"
	if err := s.CreateFrom(ctx, key, partialFile{bytes.NewReader([]byte("partial"))}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx, key, 20); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("partial file was published", err)
	}
	if entries, err := os.ReadDir(s.Root + "/uploads"); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := s.CreateFrom(ctx, key, strings.NewReader("complete")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFrom(ctx, key, strings.NewReader("stale")); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if got, err := s.Read(ctx, key, 20); err != nil || string(got) != "complete" {
		t.Fatal(string(got), err)
	}
}

func TestArchiveObjectStore(t *testing.T) {
	ctx := t.Context()
	const key = "exports/log.csv"
	const mime = "text/csv; charset=utf-8"
	const text = "中国,report"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=archive/") {
			t.Error("wrong credential")
		}
		if r.URL.Path == "/exports/absent" {
			w.WriteHeader(404)
			return
		}
		if r.URL.Path != "/exports/"+key {
			t.Error(r.URL.Path)
		}
		switch r.Method {
		case "PUT":
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != text || r.Header.Get("If-None-Match") != "*" {
				t.Error("upload", err)
			}
		case "HEAD":
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	t.Setenv("ARCHIVE_STORAGE_ENABLED", "true")
	t.Setenv("ARCHIVE_STORAGE_ENDPOINT", server.URL)
	t.Setenv("ARCHIVE_STORAGE_ACCESS_KEY", "archive")
	t.Setenv("ARCHIVE_STORAGE_SECRET_KEY", "")
	t.Setenv("ARCHIVE_STORAGE_ADDRESS_STYLE", "path")
	if _, err := blob.OpenArchive(ctx, "exports"); err == nil {
		t.Fatal("incomplete configuration")
	}
	t.Setenv("ARCHIVE_STORAGE_SECRET_KEY", "fixture-only")
	store, err := blob.OpenArchive(ctx, "exports")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CreateFrom(ctx, key, strings.NewReader(text)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DownloadURL(ctx, "absent", "a", mime, time.Minute); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	raw, err := store.DownloadURL(ctx, key, "工作 流.csv", mime, 300*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, server.URL+"/exports/"+key+"?") {
		t.Fatal("wrong address", err)
	}
	q := u.Query()
	if q.Get("X-Amz-Expires") != "300" || q.Get("X-Amz-Signature") == "" || q.Get("response-content-type") != mime || q.Get("response-content-disposition") != "attachment; filename*=UTF-8''"+url.PathEscape("工作 流.csv") {
		t.Fatal("invalid link")
	}
}
