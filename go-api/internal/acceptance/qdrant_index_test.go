package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAddQdrantIndexCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	var indexed atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.URL.Query().Get("wait") != "true" || r.Header.Get("api-key") != "local-test" {
			t.Error("incorrect index request")
		}
		var payload map[string]string
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["field_schema"] != "keyword" {
			t.Error(payload)
		}
		switch r.URL.Path {
		case "/api/collections/gone/index":
			w.WriteHeader(404)
		case "/api/collections/active/index":
			field := "metadata.doc_id"
			if indexed.Add(1) == 2 {
				field = "metadata.document_id"
			}
			if payload["field_name"] != field {
				t.Error(payload)
			}
			_, _ = w.Write([]byte(`{"result":{"status":"completed"},"status":"ok"}`))
		case "/api/collections/refused/index":
			http.Error(w, "do-not-log", http.StatusForbidden)
		default:
			t.Error(r.URL)
		}
	}))
	defer api.Close()
	d.env = append(d.env, "QDRANT_URL="+api.URL+"/api", "QDRANT_API_KEY=local-test")
	const command = "add-qdrant-index"
	d.operatorCommand(false, "", command, "--field", "")
	pgtest.Exec(t, db, `INSERT INTO dataset_collection_bindings(provider_name,model_name,collection_name) VALUES
 ('test','m','active'),('test','m','gone')`)
	out := d.run("worker", command)
	if !strings.Contains(out, `"missing":1`) || !strings.Contains(out, `"indexed":1`) || !strings.Contains(out, `"failed":0`) {
		t.Fatal(out)
	}
	pgtest.Exec(t, db, `INSERT INTO dataset_collection_bindings(provider_name,model_name,collection_name) VALUES
 ('test','m','../other'),('test','m','refused')`)
	out = d.operatorCommand(false, "", command, "--field", "metadata.document_id")
	if !strings.Contains(out, `"failed":2`) || strings.Contains(out, "do-not-log") || strings.Contains(out, "local-test") || indexed.Load() != 2 {
		t.Fatal(out)
	}
}
