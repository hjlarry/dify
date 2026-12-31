package blob_test

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestOSSPrivatePrefixAndErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS4-HMAC-SHA256 ") || !strings.Contains(r.Header.Get("Authorization"), "/cn-beijing/oss/") {
			t.Error("wrong signing configuration")
		}
		w.Header().Set("Content-Type", "application/xml")
		switch r.URL.Path {
		case "/tenant-bucket/root/x":
			if r.Header.Get("x-oss-forbid-overwrite") != "true" {
				t.Error("unconditional write")
			}
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `<Error><Code>FileAlreadyExists</Code></Error>`)
		case "/tenant-bucket/root/other":
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `<Error><Code>OperationAborted</Code></Error>`)
		case "/tenant-bucket/root/private":
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code></Error>`)
		case "/tenant-bucket/root/missing":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		case "/tenant-bucket/root/bucket":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchBucket</Code></Error>`)
		case "/tenant-bucket/":
			if r.URL.Query().Get("prefix") != "root/data/" {
				t.Error("prefix lost")
			}
			_, _ = io.WriteString(w, `<ListBucketResult><IsTruncated>true</IsTruncated><Contents><Key>root/data/item</Key></Contents></ListBucketResult>`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	t.Setenv("STORAGE_TYPE", "aliyun-oss")
	t.Setenv("ALIYUN_OSS_BUCKET_NAME", "tenant-bucket")
	t.Setenv("ALIYUN_OSS_PATH", "root/")
	t.Setenv("ALIYUN_OSS_ENDPOINT", server.URL)
	t.Setenv("ALIYUN_OSS_ACCESS_KEY", "local")
	t.Setenv("ALIYUN_OSS_SECRET_KEY", "test-only")
	t.Setenv("ALIYUN_OSS_AUTH_VERSION", "v4")
	t.Setenv("ALIYUN_CLOUDBOX_ID", "")
	t.Setenv("ALIYUN_OSS_REGION", "")
	ctx := t.Context()
	if _, err := blob.Open(ctx, ""); err == nil {
		t.Fatal("missing signature region accepted")
	}
	t.Setenv("ALIYUN_OSS_REGION", "cn-beijing")
	store, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Create(ctx, "x", []byte("key")); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if err = store.Create(ctx, "other", []byte("key")); err == nil || errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if _, err = store.Read(ctx, "private", 10); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err = store.Read(ctx, "missing", 10); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = store.Read(ctx, "bucket", 10); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if keys, err := store.ListTree(ctx, "data"); !errors.Is(err, blob.ErrKey) || keys != nil {
		t.Fatal(keys, err)
	}
}
