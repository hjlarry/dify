package adapter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

type fetch func(*http.Request) (*http.Response, error)

func (f fetch) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestImportSource(t *testing.T) {
	f := NewRemote()
	if _, err := f.Download(t.Context(), "http://127.0.0.1/file?secret=hidden", io.Discard, dsl.MaxSize); err != errFetch {
		t.Fatal(err)
	}
	for _, size := range []int{0, 17, dsl.MaxSize + 1} {
		f.client.Transport = fetch(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://raw.githubusercontent.com/org/proj/main/chat.yaml?raw=1" {
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", size)))}, nil
		})
		got, err := f.Download(t.Context(), "https://github.com/org/proj/blob/main/chat.yaml?raw=1", io.Discard, dsl.MaxSize)
		if size == 0 && err != errFetch || size == 17 && (err != nil || got != int64(size)) || size > dsl.MaxSize && !errors.Is(err, dsl.ErrSize) {
			t.Fatal(size, got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewRemote().Download(ctx, "https://example.org/app.yaml", io.Discard, dsl.MaxSize); err != errFetch {
		t.Fatal(err)
	}
}

func TestImportBlobURL(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/org/repo/blob/main/templates/blob/flow.yaml?source=/blob/file": "https://raw.githubusercontent.com/org/repo/main/templates/blob/flow.yaml?source=/blob/file",
		"https://github.com/blob/repo/blob/main/flow.yml":                                  "https://raw.githubusercontent.com/blob/repo/main/flow.yml",
		"https://github.com/org/repo/raw/main/templates/blob/flow.yaml":                    "https://github.com/org/repo/raw/main/templates/blob/flow.yaml",
		"https://example.com/templates/blob/flow.yaml":                                     "https://example.com/templates/blob/flow.yaml",
		"https://github.com/user-attachments/files/123/flow.yaml":                          "https://github.com/user-attachments/files/123/flow.yaml",
	} {
		if got, err := rawURL(url); err != nil || got != want {
			t.Fatal(url, got, err)
		}
	}
}
