package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) publishSpaceLookup(control string) (string, string) {
	d.T.Helper()
	graph := fmt.Sprintf(`{"nodes":[
 {"id":"start","data":{"type":"start","variables":[{"variable":"query","type":"text-input","required":true}]}},
 {"id":"kb","data":{"type":"knowledge-retrieval-v2","control_space_ids":["%s"],"mode":"fast","metadata_filters":{"tags":["polar-expedition"]},"top_n":2,"query_variable_selector":["start","query"]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"sources","value_selector":["kb","result"],"value_type":"array[object]"}]}}
 ],"edges":[{"source":"start","target":"kb"},{"source":"kb","target":"end"}]}`, control)
	app, key := d.publish(graph)
	d.JSON("PUT", "knowledge-fs/spaces/"+control+"/app-bindings", object{"caller_kind": "workflow", "app_id": app}, 200)
	return app, key
}

func (d *deployment) lookupSpace(key, query string) []any {
	d.T.Helper()
	data := object{"inputs": object{"query": query}, "response_mode": "blocking", "user": "reader"}
	report := d.json(key, "POST", "/v1/workflows/run", data, 200)["data"].(object)
	if report["status"] != "succeeded" {
		d.T.Fatal("workflow failed", report["error"])
	}
	return report["outputs"].(object)["sources"].([]any)
}

// spec: knowledge-quality/an-empty-workflow-retrieval-is-reported-for-classification
func TestWorkflowMissJourney(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var attempts, unavailable atomic.Int32
	var events, traces sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.Header.Get("Authorization"), ".")
		if len(parts) != 3 {
			t.Error("missing grant")
			w.WriteHeader(403)
			return
		}
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims, body object
		trace := r.Header.Get("X-Trace-Id")
		_, reused := traces.LoadOrStore(trace, true)
		if reused || json.Unmarshal(raw, &claims) != nil || claims["caller_kind"] != "workflow" || claims["control_space_id"] != control || claims["trace_id"] != trace ||
			r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["query"] != "雪山" && body["query"] != "unpublished" {
			t.Error("wrong workflow scope")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/knowledge-spaces/" + remote + "/retrieval-tests":
			filters, _ := json.Marshal(body["filters"])
			if claims["action"] != "queries.retrieval_test" || string(filters) != `{"tags":["polar-expedition"]}` {
				t.Error("bad retrieval action")
			}
			if body["query"] == "unpublished" {
				unavailable.Add(1)
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprint(w, `{"mode":"deep","traceId":"transport","answerTraceId":"history","items":[],"metrics":{"totalMs":9}}`)
		case "/knowledge-spaces/" + remote + "/failed-queries/workflow-retrieval-misses":
			id, _ := body["eventId"].(string)
			_, seen := events.LoadOrStore(id, true)
			n := attempts.Add(1)
			if claims["action"] != "queries.failed_retrieval.capture" || uuid.Validate(id) != nil || body["mode"] != "deep" || body["retrievalTraceId"] != "history" || seen != (n > 1) {
				t.Error("wrong miss or retry")
			}
			if n == 1 {
				w.WriteHeader(429)
				return
			}
			_, _ = fmt.Fprintf(w, `{"failedQueryId":"%s","verdict":"uncertain"}`, id)
		default:
			t.Error("unexpected request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	d.enableSpaces(server.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(pg, control, remote)
	d.cutoverSpaces(pg)
	d.JSON("PUT", "knowledge-fs/spaces/"+control+"/external-access", object{"workflow_enabled": true, "agent_enabled": false, "service_api_enabled": false, "personal_agent_enabled": false}, 200)
	_, key := d.publishSpaceLookup(control)
	const queue = "go:knowledge-fs:workflow-misses"
	// Break publication to just the classification queue. A successful
	// empty retrieval must not fail because its background report failed.
	if err := d.cache.Set(queue+":due", "not-a-sorted-set"); err != nil {
		t.Fatal(err)
	}
	if len(d.lookupSpace(key, "雪山")) != 0 {
		t.Fatal("failed enqueue changed the retrieval")
	}
	d.cache.Del(queue + ":due")
	stop := d.start("worker")
	request := object{"inputs": object{"query": "unpublished"}, "response_mode": "blocking", "user": "reader"}
	failed := d.json(key, "POST", "/v1/workflows/run", request, 200)["data"].(object)
	if failed["status"] != "failed" || unavailable.Load() == 0 || attempts.Load() != 0 || d.cache.Exists(queue+":due") {
		t.Fatal("an unavailable retrieval was treated as a miss")
	}
	if len(d.lookupSpace(key, "雪山")) != 0 {
		t.Fatal("not an empty retrieval")
	}
	var id string
	d.await("asynchronous classification retry", func() bool {
		jobs, _ := d.cache.ZMembers(queue + ":due")
		if len(jobs) != 1 {
			return false
		}
		id = jobs[0]
		raw, _ := d.cache.Get(queue + ":body:" + id)
		return attempts.Load() == 1 && strings.Contains(raw, `"Retries":1`)
	})
	stop()
	if _, err := d.cache.ZAdd(queue+":due", 0, id); err != nil {
		t.Fatal(err)
	}
	d.start("worker")
	d.await("workflow miss ack", func() bool { return attempts.Load() == 2 && !d.cache.Exists(queue+":body:"+id) })
}
