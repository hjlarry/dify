package transport_test

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallFiles(t *testing.T) {
	var sends, fetches atomic.Int32
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/message:send":
			sends.Add(1)
			w.Header().Set("Content-Type", "application/a2a+json")
			fmt.Fprintf(w, `{"message":{"messageId":"reply","role":"ROLE_AGENT","contextId":"ctx","parts":[{"text":"report"},
 {"raw":"cmF3","mediaType":"text/plain","filename":"one.txt","metadata":{"variable_name":"report","variable_type":"file"}},
 {"url":"https://%s/files/download?signature=fixture","mediaType":"text/plain","filename":"two.txt"}]}}`, r.Host)
		case "/files/download":
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get("signature") != "fixture" {
				t.Error("unexpected download headers")
			}
			fetches.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "remote")
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	})
	ctx := t.Context()
	id := h.submit("files", "")
	h.turn(id)
	runExternal(h.fixture)
	r := h.turn(id)
	if r.Status != "succeeded" || string(r.Output) != `"report"` || len(r.Files) != 2 {
		t.Fatalf("status=%s reason=%s files=%d", r.Status, r.Reason, len(r.Files))
	}
	receipt, err := h.flows.Runs.WaitCall(ctx, h.parent, id, 0, nil)
	if err != nil || len(receipt.Files) != 2 || receipt.Token == "" {
		t.Fatal("missing files", err)
	}
	for _, file := range r.Files {
		var fileID, key string
		if err = h.db.QueryRow(ctx, `SELECT id::text,file_key FROM tool_files WHERE tenant_id=$1 AND user_id=$2 AND agent_run_id=$3 AND name=$4`, h.tenant, h.account, id, file.Name).Scan(&fileID, &key); err != nil {
			t.Fatal(err)
		}
		if file.Reference != engine.FileReference(fileID) || !strings.HasPrefix(key, "agent-call/"+h.tenant+"/"+fileID+"/") {
			t.Fatal("mismatched file identity")
		}
		contents, err := h.apps.PackageStorage.Read(ctx, key, 100)
		if err != nil {
			t.Fatal(err)
		}
		switch file.Name {
		case "one.txt":
			if string(contents) != "raw" || file.Source != nil {
				t.Fatal("inline bytes")
			}
			var slot string
			if err = h.db.QueryRow(ctx, `SELECT output_file_slots->0->>'file_id' FROM agent_calls WHERE id=$1`, id).Scan(&slot); err != nil || slot != fileID {
				t.Fatal("file slot", slot, err)
			}
		case "two.txt":
			if string(contents) != "remote" || file.Source == nil || !strings.HasPrefix(*file.Source, "https://") || strings.ContainsAny(strings.TrimPrefix(*file.Source, "https://"), "/?") {
				t.Fatal("unsafe URL provenance")
			}
		default:
			t.Fatal("unexpected file", file.Name)
		}
	}
	if len(h.turn(id).Files) != 2 || sends.Load() != 1 || fetches.Load() != 1 {
		t.Fatal("duplicate file delivery")
	}
}

func TestExternalAgentCallFileFence(t *testing.T) {
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"thread","parts":[{"raw":"YW5zd2Vy","mediaType":"text/plain","filename":"answer.txt"}]}}`)
	})
	ctx := t.Context()
	id := h.submit("request", "")
	h.turn(id)
	command := claimExternal(h.fixture)
	// Another worker now owns the lease. Its predecessor can neither publish
	// the output nor leave behind a private object.
	pgtest.Exec(t, h.db, "UPDATE external_agent_commands SET lease_token=gen_random_uuid() WHERE invocation_id=$1", id)
	if err := h.apps.ExecuteExternal(ctx, command); err != nil {
		t.Fatal(err)
	}
	if len(command.Files) != 1 {
		t.Fatal("staging did not run")
	}
	if _, err := h.apps.PackageStorage.Size(ctx, command.Files[0].Key); err == nil {
		t.Fatal("staged object leaked")
	}
	if r := h.turn(id); r.Status != "running" || len(r.Files) != 0 {
		t.Fatal("stale files published")
	}
}

func TestExternalAgentCallFileBatchFailure(t *testing.T) {
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprintf(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"thread","parts":[{"raw":"YW5zd2Vy","mediaType":"text/plain","filename":"answer.txt"},{"url":"https://%s/missing","mediaType":"text/plain","filename":"missing.txt"}]}}`, r.Host)
	})
	ctx := t.Context()
	id := h.submit("request", "")
	h.turn(id)
	command := claimExternal(h.fixture)
	if err := h.apps.ExecuteExternal(ctx, command); err != nil {
		t.Fatal(err)
	}
	if len(command.Files) != 1 || command.Run.Error != "file_fetch_failed" {
		t.Fatalf("expected the second part to fail, staged=%d error=%s", len(command.Files), command.Run.Error)
	}
	var count int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM tool_files WHERE tenant_id=$1 AND agent_run_id=$2`, h.tenant, id).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial file batch published", err)
	}
	if _, err := h.apps.PackageStorage.Size(ctx, command.Files[0].Key); err == nil {
		t.Fatal("first object leaked")
	}
	if r := h.turn(id); r.Status == "succeeded" || len(r.Files) != 0 {
		t.Fatal("unexpected file handoff")
	}
}
