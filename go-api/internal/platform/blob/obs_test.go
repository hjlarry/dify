package blob_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestOBSVersioningAndRequestContext(t *testing.T) {
	t.Setenv("STORAGE_TYPE", "huawei-obs")
	t.Setenv("HUAWEI_OBS_ACCESS_KEY", "local")
	t.Setenv("HUAWEI_OBS_SECRET_KEY", "test-only")
	t.Setenv("HUAWEI_OBS_BUCKET_NAME", "private")
	t.Setenv("HUAWEI_OBS_PATH_STYLE", "true")
	for _, state := range []string{"Enabled", "Suspended", "empty", "missing", "wrong"} {
		t.Run(state, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || !r.URL.Query().Has("versioning") {
					t.Error("bucket state did not protect existing data", r.Method)
					w.WriteHeader(409)
					return
				}
				switch state {
				case "empty":
					w.WriteHeader(200)
				case "missing":
					w.WriteHeader(403)
				case "wrong":
					_, _ = io.WriteString(w, "<Other/>")
				default:
					_, _ = fmt.Fprintf(w, "<VersioningConfiguration><Status>%s</Status></VersioningConfiguration>", state)
				}
			}))
			defer server.Close()
			t.Setenv("HUAWEI_OBS_SERVER", server.URL)
			store, err := blob.Open(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			if err = store.Create(t.Context(), "key", []byte("key")); err == nil {
				t.Fatal("unverified conditional write")
			}
		})
	}
	started, finish := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/private/slow" {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-finish:
			}
		} else {
			w.Header().Set("Content-Length", "4")
			_, _ = io.WriteString(w, "data")
		}
	}))
	defer srv.Close()
	defer close(finish)
	t.Setenv("HUAWEI_OBS_SERVER", srv.URL)
	s, err := blob.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.Size(ctx, "slow"); done <- err }()
	select {
	case <-started:
	case err = <-done:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("missing request")
	}
	cancel()
	if b, err := s.Read(t.Context(), "fast", 8); err != nil || string(b) != "data" {
		t.Fatal(string(b), err)
	}
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request was not canceled")
	}
}
