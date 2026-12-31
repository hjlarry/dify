package acceptance_test

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func streamTrace(t testing.TB, token string) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("stream capability format")
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims object
	if err != nil || json.Unmarshal(data, &claims) != nil || claims["trace_id"] == nil {
		t.Fatal("missing trace claim")
	}
	return claims["trace_id"].(string)
}

// spec: knowledge-retrieval/pass-filters-through-admission-and-streaming
func TestKnowledgeEventStreams(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	task := uuid.NewString()
	var calls atomic.Int32
	disconnected := make(chan struct{})
	filters := object{
		"tags":            []any{" one ", "one"},
		"custom_metadata": object{"conditions": []any{object{"name": "cost", "comparison_operator": "≥", "field_type": "number", "value": 3.5}}},
	}
	expected := object{
		"tags":           []any{"one"},
		"customMetadata": object{"logicalOperator": "and", "conditions": []any{object{"name": "cost", "comparisonOperator": "≥", "fieldType": "number", "value": 3.5}}},
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Inner-Api-Key") != "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
			r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("X-KnowledgeFS-Error-Contract") != "2" {
			t.Error("unexpected upstream request")
		}
		h := w.Header()
		h.Set("Set-Cookie", "token=hidden")
		h.Set("X-Private", "hidden")
		h.Set("X-Query-Run-Id", "run")
		h.Set("X-Session-Id", "session")
		h.Set("X-Trace-Id", r.Header.Get("X-Trace-Id"))
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		if r.Method == "GET" {
			if r.URL.Path != "/research-tasks/"+task+"/events" || r.URL.Query().Get("knowledgeSpaceId") != remote || r.URL.Query().Get("cursor") != "a/b" || r.URL.Query().Get("limit") != "25" {
				t.Error("events", r.URL)
			}
			_, _ = w.Write([]byte("event: completed\ndata: {}\n\n"))
			return
		}
		var body object
		if r.URL.Path != "/queries" || r.URL.RawQuery != "" || json.NewDecoder(r.Body).Decode(&body) != nil || body["knowledgeSpaceId"] != remote || body["activeDocumentIds"] == nil || body["activeEntityIds"] == nil {
			t.Error("query body", body)
		}
		if _, found := body["mode"]; found {
			t.Error("null mode forwarded")
		}
		if body["query"] == "ok" && !reflect.DeepEqual(body["filters"], expected) {
			t.Error("stream filters", body["filters"])
		}
		if body["query"] == "again" && (body["sessionId"] != "session" || body["filters"] != nil) {
			t.Error("session retained filters", body)
		}
		switch body["query"] {
		case "bad-type":
			h.Set("Content-Type", "application/json")
		case "compressed":
			h.Set("Content-Encoding", "gzip")
		case "denied":
			h.Set("Content-Type", "application/problem+json")
			h.Set("Retry-After", "4")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"code":"limited"}`))
		case "interactive":
			_, _ = w.Write([]byte("event: delta\ndata: 第一段\n\n"))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				close(disconnected)
			case <-time.After(6 * time.Second):
				t.Error("stream was buffered or not closed")
			}
		default:
			_, _ = w.Write([]byte("event: done\ndata: {}\n\n"))
		}
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control

	d.JSON("PUT", root+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": false}, 200)
	datasetKey := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)

	base := "spaces/" + control

	d.spaceRequest("", "POST", base+"/queries", object{}, "", 503)
	for _, key := range []string{"", datasetKey} {
		path := "/console/api/knowledge-fs/query-stream"
		denied, invalid, upstreamCode := 403, 422, 503
		if key != "" {
			path = "/v1/knowledge-fs/query-stream"
			denied, invalid, upstreamCode = 401, 400, 502
		}
		d.service("", "POST", path, object{}, denied)
		d.service("wrong", "POST", path, object{}, invalid)
		d.service("bad key", "POST", path, object{}, denied)
		d.spaceRequest(key, "POST", base+"/queries/admission", object{"query": "q", "knowledgeSpaceId": remote}, "", 400)
		d.spaceRequest(key, "POST", base+"/queries/admission", object{"query": "q", "filters": object{"createdAfter": "oops"}}, "", 400)
		out := d.spaceRequest(key, "POST", base+"/queries/admission", object{"query": "x", "filters": filters}, "", 200)
		token := out["token"].(string)
		if out["operation_id"] != "createQuery" || out["url"] != d.URL+path || out["trace_id"] != streamTrace(t, token) || len(out) != 6 {
			t.Fatal("admission")
		}
		if _, err := time.Parse(time.RFC3339, out["expires_at"].(string)); err != nil {
			t.Fatal(err)
		}
		request := out["request"].(object)
		if len(request) != 6 || request["mode"] != nil || request["knowledgeSpaceId"] != remote || !reflect.DeepEqual(request["filters"], expected) {
			t.Fatal(request)
		}
		trace := map[string]string{"X-Trace-Id": out["trace_id"].(string), "Cookie": "irrelevant=1", "X-Inner-Api-Key": "never"}
		d.service(token, "POST", path, object{"query": "q"}, 400, trace)
		d.service(token, "POST", path, object{"query": strings.Repeat("q", 16384), "knowledgeSpaceId": remote}, 400, trace)
		d.service(token, "POST", path, object{"query": "q", "activeEntityIds": []any{strings.Repeat("q", 65536)}, "knowledgeSpaceId": remote}, 413, trace)
		for q, status := range map[string]int{"bad-type": upstreamCode, "compressed": upstreamCode, "denied": 429, "ok": 200} {
			request["query"] = q
			data, h := d.service(token, "POST", path, request, status, trace)
			if h.Get("Set-Cookie") != "" || h.Get("X-Private") != "" {
				t.Fatal("unapproved header")
			}
			if q == "denied" && (h.Get("Retry-After") != "4" || string(data) != `{"code":"limited"}`) {
				t.Fatal(string(data))
			}
			if q == "ok" && (h.Get("X-Accel-Buffering") != "no" || h.Get("Cache-Control") != "no-cache" || h.Get("X-Trace-Id") != out["trace_id"] || h.Get("X-Session-Id") != "session" || h.Get("X-Query-Run-Id") != "run" || string(data) != "event: done\ndata: {}\n\n") {
				t.Fatal(string(data), h)
			}
		}
		next := d.spaceRequest(key, "POST", base+"/queries/admission", object{"query": "again", "sessionId": "session"}, "", 200)
		if next["request"].(object)["filters"] != nil {
			t.Fatal("admission reused the last query's filters")
		}
		d.service(next["token"].(string), "POST", path, next["request"], 200, map[string]string{"X-Trace-Id": next["trace_id"].(string)})
	}
	cap := d.spaceRequest("", "POST", "tasks/"+task+"/stream-capability", object{"control_space_id": control}, "", 200)
	if cap["operation_id"] != "streamResearchTask" || len(cap) != 4 || cap["url"] != d.URL+"/console/api/knowledge-fs/research-tasks/"+task+"/events?knowledgeSpaceId="+remote {
		t.Fatal("task capability")
	}
	streamToken := cap["token"].(string)
	d.service(streamToken, "GET", strings.TrimPrefix(cap["url"].(string), d.URL)+"&cursor=a%2Fb", nil, 200, map[string]string{"X-Trace-Id": streamTrace(t, streamToken)})
	cap = d.spaceRequest("", "POST", base+"/query-stream-capability", nil, "", 200)
	if len(cap) != 4 || cap["operation_id"] != "createQuery" || cap["url"] != d.URL+"/console/api/knowledge-fs/query-stream" {
		t.Fatal("query capability")
	}
	streamToken = cap["token"].(string)
	raw, _ := json.Marshal(object{"knowledgeSpaceId": remote, "query": "interactive"})
	req, err := http.NewRequestWithContext(t.Context(), "POST", cap["url"].(string), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+streamToken)
	req.Header.Set("X-Trace-Id", streamTrace(t, streamToken))
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 4 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	_ = res.Body.Close()
	if err != nil || line != "event: delta\n" {
		t.Fatal(err, line)
	}
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream stream did not close")
	}
	if n := calls.Load(); n != 12 {
		t.Fatal(n)
	}
}
