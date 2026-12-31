package blob_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func roundTrip(t *testing.T, s blob.Store) {
	t.Helper()
	ctx := t.Context()
	const key = "upload_files/tenant/123.txt"
	data := []byte("保留原文")
	if err := s.Create(ctx, key, data); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, key, []byte("bad")); !errors.Is(err, os.ErrExist) {
		t.Fatal("missing create conflict", err)
	}
	if size, err := s.Size(ctx, key); err != nil || size != int64(len(data)) {
		t.Fatal(size, err)
	}
	if got, err := s.Read(ctx, key, int64(len(data))); err != nil || string(got) != string(data) {
		t.Fatal(string(got), err)
	}
	reader, size, err := s.Stream(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 3)
	_, err = io.ReadFull(reader, first)
	if closeErr := reader.Close(); err != nil || closeErr != nil || size != int64(len(data)) || string(first) != "保" {
		t.Fatal(size, string(first), err, closeErr)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.Stream(canceled, key); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx, key, 1); !errors.Is(err, blob.ErrSize) {
		t.Fatal(err)
	}
	if err := s.Replace(ctx, key, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Read(ctx, key, 8); err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
	if err := s.Remove(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Size(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx, key, 128); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("still present")
	}
	if err := s.Remove(ctx, key); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Create(cancelled, key, data); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, bad := range []string{".", "../file", "files/../../a", "/root", "a\\b", "a\x00b", ""} {
		if _, err := s.Size(ctx, bad); !errors.Is(err, blob.ErrKey) {
			t.Fatal(bad, err)
		}
		if _, err := s.Read(ctx, bad, 4); !errors.Is(err, blob.ErrKey) {
			t.Fatalf("%q %v", bad, err)
		}
	}
}
func TestLocalObjects(t *testing.T) {
	for _, kind := range []string{"opendal", "local"} {
		dir := t.TempDir()
		t.Setenv("STORAGE_TYPE", kind)
		t.Setenv("STORAGE_LOCAL_PATH", dir)
		t.Setenv("OPENDAL_SCHEME", "fs")
		s, err := blob.Open(t.Context(), dir)
		if err != nil || s.Kind() != kind {
			t.Fatal(err)
		}
		roundTrip(t, s)
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := s.Create(t.Context(), "link/test.txt", []byte("bad")); err == nil {
			t.Fatal("followed link outside root")
		}
	}
}

func TestObjectStoreProtocol(t *testing.T) {
	for _, kind := range []string{"opendal", "s3", "oci-storage"} {
		t.Run(kind, func(t *testing.T) {
			var mu sync.Mutex
			var data []byte
			var heads int
			prefix := ""
			if kind == "opendal" {
				prefix = "objects/"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "oci-storage" && !strings.Contains(r.Header.Get("Authorization"), "/us-phoenix-1/s3/") {
					t.Error("wrong OCI signing region")
				}
				if r.URL.Query().Get("list-type") == "2" {
					if r.URL.Query().Get("prefix") != prefix+"upload_files/" || r.URL.Query().Get("delimiter") != "/" {
						t.Error(r.URL)
					}
					w.Header().Set("Content-Type", "application/xml")
					if r.URL.Query().Get("continuation-token") == "" {
						_, _ = io.WriteString(w, `<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>page2</NextContinuationToken><Contents><Key>`+prefix+`upload_files/a</Key></Contents></ListBucketResult>`)
					} else {
						_, _ = io.WriteString(w, `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>`+prefix+`upload_files/b</Key></Contents><Contents><Key>other/no</Key></Contents><Contents><Key>`+prefix+`upload_files/a/nested</Key></Contents></ListBucketResult>`)
					}
					return
				}
				if r.URL.Path != "/docs/"+prefix+"upload_files/tenant/123.txt" || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=local/") {
					t.Error(r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch r.Method {
				case "PUT":
					if data == nil && r.Header.Get("If-None-Match") != "*" {
						t.Error("no create precondition")
					}
					if data != nil && r.Header.Get("If-None-Match") == "*" {
						w.WriteHeader(412)
						return
					}
					var err error
					data, err = io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
				case "HEAD":
					heads++
					if data == nil {
						w.WriteHeader(404)
						return
					}
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				case "GET":
					if data == nil {
						w.WriteHeader(404)
						return
					}
					_, _ = w.Write(data)
				case "DELETE":
					data = nil
					w.WriteHeader(204)
				default:
					t.Error("unexpected operation", r.Method)
				}
			}))
			defer server.Close()
			t.Setenv("STORAGE_TYPE", kind)
			t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
			t.Setenv("S3_ENDPOINT", server.URL)
			t.Setenv("S3_ACCESS_KEY", "local")
			t.Setenv("S3_SECRET_KEY", "testing")
			t.Setenv("S3_BUCKET_NAME", "docs")
			t.Setenv("S3_USE_AWS_MANAGED_IAM", "false")
			t.Setenv("S3_ADDRESS_STYLE", "path")
			if kind == "oci-storage" {
				t.Setenv("OCI_BUCKET_NAME", "docs")
				t.Setenv("OCI_ACCESS_KEY", "local")
				t.Setenv("OCI_SECRET_KEY", "testing")
				t.Setenv("OCI_REGION", "us-phoenix-1")
				t.Setenv("OCI_ENDPOINT", "")
				t.Setenv("S3_ACCESS_KEY", "unrelated")
				t.Setenv("S3_BUCKET_NAME", "other")
				if _, err := blob.Open(t.Context(), ""); err == nil {
					t.Fatal("missing OCI endpoint accepted")
				}
				t.Setenv("OCI_ENDPOINT", server.URL)
			}
			t.Setenv("OPENDAL_SCHEME", "s3")
			t.Setenv("OPENDAL_S3_ROOT", "/objects/")
			t.Setenv("OPENDAL_S3_ENDPOINT", server.URL)
			t.Setenv("OPENDAL_S3_BUCKET", "docs")
			t.Setenv("OPENDAL_S3_ACCESS_KEY_ID", "local")
			t.Setenv("OPENDAL_S3_SECRET_ACCESS_KEY", "testing")
			t.Setenv("OPENDAL_S3_ENABLE_VIRTUAL_HOST_STYLE", "false")
			s, err := blob.Open(t.Context(), "")
			if err != nil || s.Kind() != kind {
				t.Fatal(err)
			}
			roundTrip(t, s)
			mu.Lock()
			if heads != 2 {
				t.Errorf("metadata lookups: %d", heads)
			}
			mu.Unlock()
			var names []string
			err = s.Visit(t.Context(), "upload_files", func(page []string) error { names = append(names, page...); return nil })
			if err != nil || strings.Join(names, ",") != "a,b" {
				t.Fatal(names, err)
			}
		})
	}
}

func TestConcurrentCachePublication(t *testing.T) {
	s := blob.Local{Root: t.TempDir()}
	ctx := t.Context()
	key := "website_files/tenant/job.json"
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		wg.Go(func() {
			data := strings.Repeat(string(rune('A'+i)), 1<<20)
			<-start
			if err := s.Create(ctx, key, []byte(data)); err != nil && !errors.Is(err, os.ErrExist) {
				t.Error(err)
				return
			}
			for range 3 {
				raw, err := s.Read(ctx, key, 1<<20)
				if err != nil || len(raw) != len(data) || string(raw) != strings.Repeat(string(raw[0]), len(data)) {
					t.Error("partial object", len(raw), err)
					return
				}
				if err = s.Replace(ctx, key, []byte(data)); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	entries, err := os.ReadDir(filepath.Join(s.Root, "website_files/tenant"))
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}
