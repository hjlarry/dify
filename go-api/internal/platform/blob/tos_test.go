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

func TestTOSOverwritesAndContinuation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TOS4-HMAC-SHA256 ") || !strings.Contains(r.Header.Get("Authorization"), "/cn-beijing/tos/") {
			t.Error("wrong signing configuration")
		}
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/tenant-bucket/write":
			if r.Header.Get("x-tos-forbid-overwrite") != "true" {
				t.Error("missing precondition")
			}
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"Code":"FileAlreadyExists","Message":"exists"}`)
		case "/tenant-bucket/locked":
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"Code":"AccessDenied","Message":"locked"}`)
		case "/tenant-bucket":
			q := r.URL.Query()
			if q.Get("prefix") != "items/" || q.Get("max-keys") != "100" {
				t.Error("missing prefix or page limit")
			}
			if token := q.Get("continuation-token"); token != "" && token != "opaque+/=" {
				t.Error("incorrect token")
			}
			_, _ = io.WriteString(w, `{"IsTruncated":true,"NextContinuationToken":"opaque+/=","Contents":[{"Key":"items/first","Size":1}]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	t.Setenv("STORAGE_TYPE", "volcengine-tos")
	t.Setenv("VOLCENGINE_TOS_BUCKET_NAME", "tenant-bucket")
	t.Setenv("VOLCENGINE_TOS_ENDPOINT", server.URL)
	t.Setenv("VOLCENGINE_TOS_ACCESS_KEY", "local")
	t.Setenv("VOLCENGINE_TOS_SECRET_KEY", "test-only")
	t.Setenv("VOLCENGINE_TOS_REGION", "")
	ctx := t.Context()
	if _, err := blob.Open(ctx, ""); err == nil {
		t.Fatal("missing region accepted")
	}
	t.Setenv("VOLCENGINE_TOS_REGION", "cn-beijing")
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Create(ctx, "write", []byte("key")); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if _, err = s.Read(ctx, "locked", 10); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if keys, err := s.ListTree(ctx, "items"); !errors.Is(err, blob.ErrKey) || keys != nil {
		t.Fatal(keys, err)
	}
}
