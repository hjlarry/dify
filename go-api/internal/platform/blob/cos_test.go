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

func TestCOSBucketVersioningAndSettings(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "tencent-cos")
	t.Setenv("TENCENT_COS_BUCKET_NAME", "test-1234567890")
	t.Setenv("TENCENT_COS_REGION", "ap-shanghai")
	t.Setenv("TENCENT_COS_SECRET_ID", "local")
	t.Setenv("TENCENT_COS_SECRET_KEY", "test-only")
	t.Setenv("TENCENT_COS_CUSTOM_DOMAIN", "")
	t.Setenv("TENCENT_COS_SCHEME", "https")
	if s, err := blob.Open(t.Context(), ""); err != nil || s.Kind() != "tencent-cos" {
		t.Fatal(err)
	}
	for _, status := range []string{"Enabled", "Suspended", "Denied", "Missing", "Disabled"} {
		t.Run(status, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.Contains(r.Header.Get("Authorization"), "q-ak=local") {
					t.Error("missing auth")
				}
				if r.Method == http.MethodGet && r.URL.Query().Has("versioning") {
					switch status {
					case "Denied":
						w.WriteHeader(403)
						_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code></Error>`)
					case "Missing":
						w.WriteHeader(200)
					case "Disabled":
						_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
					default:
						_, _ = io.WriteString(w, "<VersioningConfiguration><Status>"+status+"</Status></VersioningConfiguration>")
					}
					return
				}
				if r.Method != http.MethodPut || status != "Disabled" || r.Header.Get("x-cos-forbid-overwrite") != "true" {
					t.Error("unsafe request", r.Method)
				}
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `<Error><Code>FileAlreadyExists</Code></Error>`)
			}))
			defer srv.Close()
			t.Setenv("TENCENT_COS_SCHEME", "http")
			t.Setenv("TENCENT_COS_CUSTOM_DOMAIN", strings.TrimPrefix(srv.URL, "http://"))
			s, err := blob.Open(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			err = s.Create(t.Context(), "key", []byte("private"))
			if err == nil || errors.Is(err, fs.ErrExist) != (status == "Disabled") {
				t.Fatal(err)
			}
			if status == "Denied" && !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}
		})
	}
}
