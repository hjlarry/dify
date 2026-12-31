package blob_test

import (
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestGoogleStorageSettings(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "google-storage")
	t.Setenv("GOOGLE_STORAGE_BUCKET_NAME", "private")
	t.Setenv("STORAGE_EMULATOR_HOST", "")
	for _, encoded := range []string{"invalid!", base64.StdEncoding.EncodeToString([]byte(`{"type":"authorized_user"}`))} {
		t.Setenv("GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64", encoded)
		if _, err := blob.Open(t.Context(), ""); err == nil {
			t.Fatal("invalid service account accepted")
		}
	}
	t.Setenv("STORAGE_EMULATOR_HOST", "http://127.0.0.1:1234")
	if _, err := blob.Open(t.Context(), ""); err == nil {
		t.Fatal("credentialed emulator accepted")
	}
	t.Setenv("GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64", "")
	t.Setenv("STORAGE_EMULATOR_HOST", "http://host.invalid")
	if _, err := blob.Open(t.Context(), ""); err == nil {
		t.Fatal("remote emulator accepted")
	}
}

func TestGoogleStorageContinuationAndErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/storage/v1/b/private/o" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":403,"message":"private"}}`)
			return
		}
		q := r.URL.Query()
		if q.Get("maxResults") != "100" {
			t.Error("missing limit")
		}
		switch q.Get("pageToken") {
		case "":
			if q.Get("prefix") == "repeat/" {
				_, _ = io.WriteString(w, `{"nextPageToken":"n /+%","items":[{"name":"repeat/file"}]}`)
			} else {
				_, _ = io.WriteString(w, `{"nextPageToken":"n /+%","items":[{"name":"data/file"}]}`)
			}
		case "n /+%":
			switch q.Get("prefix") {
			case "data/":
				_, _ = io.WriteString(w, `{"items":[{"name":"data/nested/file"}]}`)
			case "repeat/":
				_, _ = io.WriteString(w, `{"nextPageToken":"n /+%"}`)
			default:
				t.Error("bad prefix")
			}
		default:
			t.Error("bad page token")
		}
	}))
	defer server.Close()
	t.Setenv("STORAGE_TYPE", "google-storage")
	t.Setenv("STORAGE_EMULATOR_HOST", server.URL)
	t.Setenv("GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64", "")
	t.Setenv("GOOGLE_STORAGE_BUCKET_NAME", "private")
	ctx := t.Context()
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := s.ListTree(ctx, "data")
	if err != nil || !slices.Equal(keys, []string{"data/file", "data/nested/file"}) {
		t.Fatal(err, keys)
	}
	if keys, err = s.ListTree(ctx, "repeat"); keys != nil || !errors.Is(err, blob.ErrKey) {
		t.Fatal(err, keys)
	}
	if _, err = s.Read(ctx, "secret", 1024); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = s.Remove(ctx, "secret"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
}
