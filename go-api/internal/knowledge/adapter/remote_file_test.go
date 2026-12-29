package adapter

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestRemoteFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("encoded request")
		}
		switch r.URL.Path {
		case "/gone":
			w.WriteHeader(410)
			return
		case "/denied":
			w.WriteHeader(403)
			return
		case "/too-large":
			w.Header().Set("Content-Length", "1048577")
			return
		case "/chunked":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("x", (1<<20)+1))
			return
		case "/encoding":
			w.Header().Set("Content-Encoding", "other")
			return
		case "/bad":
			w.Header().Set("Content-Disposition", `attachment; filename="../bad"`)
			return
		case "/fallback":
			if r.Method == "HEAD" {
				w.WriteHeader(405)
				return
			}
		}
		w.Header().Set("Content-Disposition", `attachment; filename="demo.png"`)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", "4")
		fmt.Fprint(w, "abcd")
	}))
	defer server.Close()
	f := RemoteFiles{client: server.Client()}
	l := domain.UploadLimits{File: 1, Image: 1}
	for _, p := range []string{"/normal", "/fallback"} {
		info, err := f.Info(t.Context(), server.URL+p)
		if err != nil || info["file_type"] != "image/png" || info["file_length"] != int64(4) {
			t.Fatal(info, err)
		}
		v, err := f.Fetch(t.Context(), server.URL+p, l)
		if err != nil || v.Source != server.URL+p || v.Name != "demo.png" || v.Media != "image/png" || string(v.Data) != "abcd" {
			t.Fatal(v, err)
		}
	}
	for k, want := range map[string]string{"/too-large": "file_too_large", "/chunked": "file_too_large", "/bad": "remote_file_invalid_response", "/gone": "remote_file_not_found", "/denied": "remote_file_access_denied", "/encoding": "remote_file_invalid_response"} {
		_, err := f.Fetch(t.Context(), server.URL+k, l)
		var e *identity.Rejection
		if !errors.As(err, &e) || e.Code != want {
			t.Fatal(k, err)
		}
	}
	for uri, want := range map[string]string{"ftp://example.com": "remote_file_invalid_url", server.URL: "remote_file_url_blocked"} {
		_, err := NewRemoteFiles().Fetch(t.Context(), uri, l)
		var e *identity.Rejection
		if !errors.As(err, &e) || e.Code != want {
			t.Fatal(uri, err)
		}
	}
}
