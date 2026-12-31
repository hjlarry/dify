package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentBindingFiles(t *testing.T) {
	backend := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if r.Header.Get("Authorization") != "Bearer secret" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&data) != nil || data["backend_binding_ref"] != "private" {
			t.Error(r.URL, data)
			w.WriteHeader(400)
			return
		}
		switch data["path"] {
		case "bad":
			w.WriteHeader(409)
			_, _ = fmt.Fprint(w, `{"detail":{"code":"binding_inactive","message":"No session"},"internal":"hidden"}`)
			return
		case "other":
			_, _ = fmt.Fprint(w, `{"path":"file","entries":[],"truncated":false,"token":"hidden"}`)
			return
		case "partial":
			_, _ = fmt.Fprint(w, `{"path":"file","binary":true}`)
			return
		case "large":
			_, _ = fmt.Fprint(w, strings.Repeat("x", 4<<20))
			return
		case "slow":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		switch r.URL.Path {
		case "/internal/execution-bindings/files/list":
			if data["path"] != "." || len(data) != 2 {
				t.Error(data)
			}
			_, _ = fmt.Fprint(w, `{"path":".","entries":[{"name":"link","type":"symlink","size":20}],"truncated":false}`)
		case "/internal/execution-bindings/files/read":
			if data["path"] != "a b" || data["max_bytes"] != float64(262144) || len(data) != 3 {
				t.Error(data)
			}
			_, _ = fmt.Fprint(w, `{"path":"a b","binary":false,"truncated":true,"text":"内容"}`)
		case "/internal/execution-bindings/files/download":
			if data["path"] != "work/dir" || len(data) != 3 || data["execution_context"].(map[string]any)["agent_id"] != "agent" {
				t.Error(data)
			}
			_, _ = fmt.Fprint(w, `{"reference":"file-id"}`)
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}, 0)
	api := backend.Inspector(3 * time.Second)
	defer api.Close()
	if api.download != 3*time.Second || api.idle != time.Second || api.client.Transport.(*http.Transport).ResponseHeaderTimeout != 0 || backend.client.Transport.(*http.Transport).ResponseHeaderTimeout != time.Second {
		t.Fatal("file and stream timeouts must be independent")
	}
	ctx := t.Context()
	list, err := api.ListBindingFiles(ctx, "private", ".")
	if err != nil || len(list.Entries) != 1 || *list.Entries[0].Name != "link" || list.Entries[0].MTime != nil || *list.Truncated {
		t.Fatal(list, err)
	}
	file, err := api.ReadBindingFile(ctx, "private", "a b")
	if err != nil || *file.Text != "内容" || *file.Binary || !*file.Truncated {
		t.Fatal(file, err)
	}
	ref, err := api.DownloadBindingFile(ctx, "private", "work/dir", map[string]any{"agent_id": "agent"})
	if err != nil || ref != "file-id" {
		t.Fatal(ref, err)
	}
	var failure *domain.AgentBackendFailure
	if _, err = api.ReadBindingFile(ctx, "private", "bad"); !errors.As(err, &failure) || failure.Status != 409 || failure.Code != "binding_inactive" || failure.Message != "No session" {
		t.Fatal(err)
	}
	for _, path := range []string{"other", "large"} {
		if _, err = api.ListBindingFiles(ctx, "private", path); !errors.Is(err, domain.ErrAgentUnavailable) {
			t.Fatal(path, err)
		}
	}
	if _, err = api.ReadBindingFile(ctx, "private", "partial"); !errors.Is(err, domain.ErrAgentUnavailable) {
		t.Fatal(err)
	}
	short := backend.Inspector(50 * time.Millisecond)
	defer short.Close()
	if _, err = short.DownloadBindingFile(ctx, "private", "slow", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestAgentScanResponse(t *testing.T) {
	for _, body := range []string{`{"completed":false}`, `{"completed":"true"}`, `{"completed":1}`, `{"private":"detail"}`, `{"completed":true}{}`} {
		client := testAgent(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }, 0)
		inspector := client.Inspector(time.Minute)
		err := inspector.CollectSandboxUsage(t.Context(), "proj")
		inspector.Close()
		if !errors.Is(err, domain.ErrAgentUnavailable) {
			t.Fatal(body, err)
		}
	}
	client := testAgent(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("unexpected scan") }, 0)
	client.token = ""
	if err := client.CollectSandboxUsage(t.Context(), "proj"); !errors.Is(err, domain.ErrAgentRequest) {
		t.Fatal(err)
	}
}
