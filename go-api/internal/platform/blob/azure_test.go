package blob_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestAzureStorageConfiguration(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "azure-blob")
	t.Setenv("AZURE_BLOB_ACCOUNT_NAME", "fixture")
	t.Setenv("AZURE_BLOB_ACCOUNT_URL", "https://fixture.blob.core.windows.net")
	t.Setenv("AZURE_BLOB_CONTAINER_NAME", "private")
	t.Setenv("AZURE_BLOB_ACCOUNT_KEY", "managedidentity")
	if s, err := blob.Open(t.Context(), ""); err != nil || s.Kind() != "azure-blob" {
		t.Fatal(err)
	}
	for field, value := range map[string]string{"ACCOUNT_URL": "http://fixture.invalid", "ACCOUNT_KEY": "invalid key", "CONTAINER_NAME": "../bad", "ACCOUNT_NAME": ""} {
		t.Run(field, func(t *testing.T) {
			t.Setenv("AZURE_BLOB_ACCOUNT_KEY", "dGVzdA==")
			t.Setenv("AZURE_BLOB_"+field, value)
			if _, err := blob.Open(t.Context(), ""); err == nil {
				t.Fatal("accepted invalid settings")
			}
		})
	}
}

func TestAzureStorageFailureIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned request")
		}
		switch r.URL.Path {
		case "/private/locked":
			if r.Header.Get("If-None-Match") == "*" {
				w.Header().Set("x-ms-error-code", "ConditionNotMet")
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.Header().Set("x-ms-error-code", "AuthorizationPermissionMismatch")
			w.WriteHeader(http.StatusForbidden)
		case "/private":
			w.Header().Set("Content-Type", "application/xml")
			name := "dir/one"
			if r.URL.Query().Get("marker") != "" {
				name = "other/two"
			}
			_, _ = io.WriteString(w, `<EnumerationResults><Blobs><Blob><Name>`+name+`</Name></Blob></Blobs><NextMarker>next-`+name+`</NextMarker></EnumerationResults>`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("STORAGE_TYPE", "azure-blob")
	t.Setenv("AZURE_BLOB_ACCOUNT_NAME", "fixture")
	t.Setenv("AZURE_BLOB_ACCOUNT_URL", server.URL)
	t.Setenv("AZURE_BLOB_ACCOUNT_KEY", "dGVzdA==")
	t.Setenv("AZURE_BLOB_CONTAINER_NAME", "private")
	ctx := t.Context()
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Create(ctx, "locked", []byte("key")); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if _, err = s.Size(ctx, "locked"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = s.Remove(ctx, "locked"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if keys, err := s.ListTree(ctx, "dir"); !errors.Is(err, blob.ErrKey) || keys != nil {
		t.Fatal(keys, err)
	}
	if _, err = s.Read(ctx, "dir/../bad", 50); !errors.Is(err, blob.ErrKey) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err = s.Replace(canceled, "key", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
