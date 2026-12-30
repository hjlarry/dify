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

func TestRemoteDeploymentFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("expected identity")
		}
		w.Header().Set("Content-Disposition", `attachment; filename="original.txt"`)
		switch r.URL.Path {
		case "/a name.png":
			w.Header().Set("Content-Type", "text/plain")
		case "/large.png":
			if r.Method == "GET" {
				t.Error("download after oversize HEAD")
			}
			w.Header().Set("Content-Length", "1048577")
			return
		case "/chunk.png":
			if r.Method == "GET" {
				w.(http.Flusher).Flush()
				fmt.Fprint(w, strings.Repeat("x", 1048577))
			}
			return
		case "/fallback/":
			if r.Method == "HEAD" {
				w.WriteHeader(405)
				return
			}
		case "/encoding":
			w.Header().Set("Content-Encoding", "gzip")
		case "/":
			if r.Method == "GET" {
				w.Header().Set("Content-Disposition", `attachment; filename="different.txt"`)
			}
		default:
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, "remote")
	}))
	defer server.Close()
	remote := RemoteFiles{client: server.Client()}
	limits := domain.UploadLimits{File: 15, Image: 1}
	for _, suffix := range []string{"/", "/fallback/", "/a%20name.png"} {
		file, err := remote.FetchDeployment(t.Context(), server.URL+suffix, limits)
		if err != nil || string(file.Data) != "remote" || file.Source != server.URL+suffix {
			t.Fatal(suffix, err)
		}
		if strings.HasSuffix(suffix, ".png") {
			if file.Name != "a name.png" || file.Media != "image/png" {
				t.Fatal(file)
			}
		} else if file.Name != "original.txt" {
			t.Fatal(file.Name)
		}
	}
	for _, suffix := range []string{"/large.png", "/chunk.png"} {
		if _, err := remote.FetchDeployment(t.Context(), server.URL+suffix, limits); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatal(suffix, err)
		}
	}
	if _, err := remote.FetchDeployment(t.Context(), server.URL+"/encoding", limits); !errors.Is(err, invalidRemote) {
		t.Fatal(err)
	}
	if _, err := NewRemoteFiles().FetchDeployment(t.Context(), server.URL+"/", limits); err == nil {
		t.Fatal("unrestricted remote transport")
	}
}
