package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeFSIndexBridge(t *testing.T) {
	var calls, windows atomic.Int32
	var fail atomic.Bool
	var packed []byte
	for range 2049 {
		id := uuid.New()
		packed = append(packed, id[:]...)
	}
	first, last := uuid.UUID(packed[:16]).String(), uuid.UUID(packed[2048*16:]).String()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("api-key") != "private-qdrant" {
			t.Error("missing cluster key")
		}
		path := r.URL.Path
		if r.Method == "GET" {
			if strings.Contains(path, "fts_") {
				_, _ = w.Write([]byte(`{"status":"ok","result":{"config":{"params":{"vectors":{},"sparse_vectors":{"lexical":{}}}}}}`))
			} else if strings.Contains(path, "dense_") {
				_, _ = w.Write([]byte(`{"status":"ok","result":{"config":{"params":{"vectors":{"size":2,"distance":"Cosine"}}}}}`))
			} else {
				http.NotFound(w, r)
			}
			return
		}
		var body struct {
			Filter struct {
				Must []struct {
					IDs []string `json:"has_id"`
				}
			}
		}
		if !strings.HasSuffix(path, "/points/search") || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Filter.Must) == 0 {
			t.Error("missing filter")
			w.WriteHeader(500)
			return
		}
		ids := body.Filter.Must[0].IDs
		if (len(ids) != 2048 || ids[0] != first) && (len(ids) != 1 || ids[0] != last) {
			t.Error("unexpected partition")
			w.WriteHeader(500)
			return
		}
		windows.Add(1)
		if len(ids) == 1 && fail.Load() {
			http.Error(w, "private-qdrant", 500)
			return
		}
		_ = json.NewEncoder(w).Encode(object{"status": "ok", "result": []object{{"id": ids[0], "score": .75}}})
	}))
	defer provider.Close()
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.env = append(d.env, "VECTOR_STORE=qdrant", "QDRANT_URL="+provider.URL, "QDRANT_API_KEY=private-qdrant", "INNER_API_KEY_FOR_PLUGIN=bridge")
	d.start("api")
	const requestID = "X-Knowledge-FS-Request-Id"
	const deadline = "X-Knowledge-FS-Deadline-Ms"
	for _, kind := range []string{"vectors", "texts"} {
		path := "/inner/api/knowledge-fs/" + kind
		headers := map[string]string{"X-Inner-Api-Key": "bridge", requestID: first}
		scope := object{"tenant_id": uuid.NewString(), "knowledge_space_id": uuid.NewString()}
		data := object{"operation": "search", "scope": scope, "ids": base64.StdEncoding.EncodeToString(packed)}
		if kind == "vectors" {
			scope["kind"], scope["dimension"], scope["vector_space_id"] = "dense", 2, "v"
			data["query_vector"] = []int{1, 0}
		} else {
			scope["index_version"] = "database-fts@1"
			data["query"] = "term"
		}
		before := calls.Load()
		d.service("", "POST", path, data, 404)
		d.service("", "POST", path, object{}, 400, headers)
		for _, bad := range []string{"0", "-1", "123.4", "9007199254740992", ""} {
			headers[deadline] = bad
			d.service("", "POST", path, data, 400, headers)
		}
		headers[deadline] = "1"
		d.service("", "POST", path, data, 503, headers)
		if calls.Load() != before {
			t.Fatal("invalid or expired operation reached provider")
		}
		headers[deadline] = strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10)
		fail.Store(false)
		raw, h := d.service("", "POST", path, data, 200, headers)
		var result struct {
			Batches         [][]struct{ ID string } `json:"match_batches"`
			Points, Matches []object
		}
		if json.Unmarshal(raw, &result) != nil || len(result.Batches) != 2 || len(result.Batches[0]) != 1 || len(result.Batches[1]) != 1 || result.Batches[0][0].ID != first || result.Batches[1][0].ID != last || result.Matches == nil || result.Points == nil {
			t.Fatal(string(raw))
		}
		if kind == "texts" && h.Get(requestID) != first {
			t.Fatal(h)
		}
		fail.Store(true)
		headers[requestID] = "invalid"
		raw, h = d.service("", "POST", path, data, 503, headers)
		if strings.Contains(string(raw), "private-qdrant") || strings.Contains(string(raw), first) {
			t.Fatal("partial or unsanitized result")
		}
		if _, err := uuid.Parse(h.Get(requestID)); kind == "texts" && err != nil {
			t.Fatal(h)
		}
	}
	if windows.Load() != 8 {
		t.Fatal(windows.Load())
	}
}
