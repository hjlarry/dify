package adapter

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestMCPMetadataTransport(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Accept") != "application/json" {
			t.Error(r.Header)
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/client", http.StatusFound)
		case "/large":
			_, _ = w.Write([]byte(strings.Repeat("x", 100000)))
		case "/client":
			_, _ = w.Write([]byte("{}"))
		default:
			w.WriteHeader(502)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	if _, err := NewMCPMetadataFetcher()(ctx, server.URL+"/client"); err == nil {
		t.Fatal("public client accepted loopback")
	}
	fetch := mcpMetadataFetcher(server.Client())
	for _, bad := range []string{server.URL + "/redirect", server.URL + "/missing", "http://127.0.0.1/"} {
		if _, err := fetch(ctx, bad); err == nil {
			t.Fatal("unexpected metadata", bad)
		}
	}
	if raw, err := fetch(ctx, server.URL+"/client"); err != nil || string(raw) != "{}" {
		t.Fatal(err)
	}
	if raw, err := fetch(ctx, server.URL+"/large"); err != nil || len(raw) != domain.ClientMetadataLimit+1 {
		t.Fatal(len(raw), err)
	}
}
