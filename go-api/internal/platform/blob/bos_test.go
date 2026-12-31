package blob_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestBOSAtomicWriteAndCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tenant-bucket/key":
			if r.Header.Get("x-bce-forbid-overwrite") != "true" {
				t.Error("missing BOS precondition")
			}
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"code":"ObjectAlreadyExists","message":"exists"}`)
		case "/tenant-bucket/private":
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"code":"AccessDenied","message":"denied"}`)
		case "/tenant-bucket/slow":
			if r.Method != http.MethodDelete {
				t.Error(r.Method)
			}
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	defer close(stop)
	t.Setenv("STORAGE_TYPE", "baidu-obs")
	t.Setenv("BAIDU_OBS_BUCKET_NAME", "tenant-bucket")
	t.Setenv("BAIDU_OBS_ENDPOINT", server.URL)
	t.Setenv("BAIDU_OBS_ACCESS_KEY", "local")
	t.Setenv("BAIDU_OBS_SECRET_KEY", "test-only")
	ctx := t.Context()
	store, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Create(ctx, "key", []byte("key")); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if _, err = store.Read(ctx, "private", 10); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- store.Remove(cancelCtx, "slow") }()
	select {
	case <-started:
	case err = <-done:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("no delete request")
	}
	cancel()
	select {
	case err = <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("delete did not stop on cancellation")
	}
}
