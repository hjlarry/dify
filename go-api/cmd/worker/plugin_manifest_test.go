package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/adapter"
)

func TestPluginManifestResolution(t *testing.T) {
	const identifier = "org/model:1.0.0@0123456789abcdef0123456789abcdef"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"plugin_ids"`
		}
		if r.URL.Path != "/api/v1/plugins/batch" || r.Method != "POST" || r.Header.Get("X-Dify-Version") != "1.21.1" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.IDs) != 1 {
			t.Error("unexpected marketplace request")
			http.Error(w, "unexpected", 400)
			return
		}
		calls.Add(1)
		switch body.IDs[0] {
		case "org/model", "wrong/package":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"plugins": []any{map[string]string{"plugin_id": "org/model", "latest_version": "1.0.0", "latest_package_identifier": identifier, "status": "active"}}}})
		case "org/missing":
			_, _ = w.Write([]byte(`{"data":{"plugins":[]}}`))
		case "org/busy":
			http.Error(w, "later", http.StatusServiceUnavailable)
		default:
			t.Error("unexpected package")
		}
	}))
	defer server.Close()
	p := adapter.Packages{HTTP: server.Client(), MarketplaceURL: server.URL}
	input := filepath.Join(t.TempDir(), "inventory")
	if err := os.WriteFile(input, []byte(`{"tenant_id":"a","plugins":["org/model","org/missing","org/missing","org/busy"]}
{"tenant_id":"b","plugins":["wrong/package","org/model"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := resolvePluginManifest(t.Context(), input, &p)
	if err != nil || calls.Load() != 4 || len(result.Packages) != 1 || result.Packages["org/model"] != identifier || !slices.Equal(result.Missing, []string{"org/missing", "org/busy", "wrong/package"}) {
		t.Fatal(result, calls.Load(), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = resolvePluginManifest(ctx, input, &p); !errors.Is(err, context.Canceled) || calls.Load() != 4 {
		t.Fatal("cancelled", err)
	}
}
