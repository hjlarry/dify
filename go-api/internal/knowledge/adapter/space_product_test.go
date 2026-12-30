package adapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestProductJSONRequest(t *testing.T) {
	type record struct{ path, method, id, body string }
	sent := make(chan record, 8)
	client, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer short-lived" || r.Header.Get("X-Trace-Id") != "trace" || r.Header.Get("X-KnowledgeFS-Error-Contract") != "2" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("missing product authorization")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if len(body) > 0 && r.Header.Get("Content-Type") != "application/json" {
			t.Error("media type")
		}
		sent <- record{r.URL.RequestURI(), r.Method, r.Header.Get("Idempotency-Key"), string(body)}
		w.Header().Set("Content-Type", "application/vendor+json; charset=utf-8")
		_, _ = io.WriteString(w, `[{"id":1234567890123456789}]`)
	}, time.Second)
	g.Product, g.Connection = true, ""
	prefix := "/prefix/knowledge-spaces/" + g.Space
	for _, tc := range []struct {
		name, resource string
		v              domain.ProductCall
		want           record
	}{
		{"listSources", "", domain.ProductCall{Query: map[string]string{"cursor": "a b+", "limit": "10"}}, record{path: prefix + "/sources?cursor=a+b%2B&limit=10", method: "GET"}},
		{"getDocumentProcessingTask", "run", domain.ProductCall{Path: map[string]string{"documentId": "文件 a"}}, record{path: prefix + "/documents/%E6%96%87%E4%BB%B6%20a/processing-tasks/run", method: "GET"}},
		{"getTrace", "trace-id", domain.ProductCall{}, record{path: "/prefix/queries/trace-id?knowledgeSpaceId=" + g.Space, method: "GET"}},
		{"getCompilationJob", "job", domain.ProductCall{}, record{path: "/prefix/jobs/job?knowledgeSpaceId=" + g.Space, method: "GET"}},
		{"createSource", "", domain.ProductCall{Payload: domain.Object{"title": "云 & 飞"}, Idempotency: "abc-1234"}, record{prefix + "/sources", "POST", "abc-1234", `{"title":"云 & 飞"}`}},
	} {
		g.Operation, g.Resource = tc.name, tc.resource
		got, err := client.ProductJSON(t.Context(), g, tc.v)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if r := <-sent; r != tc.want {
			t.Fatal(tc.name, r, tc.want)
		}
		if got.([]any)[0].(domain.Object)["id"] != json.Number("1234567890123456789") {
			t.Fatal(got)
		}
	}
}

func TestProductJSONRequestLimits(t *testing.T) {
	var calls atomic.Int32
	c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }, time.Second)
	g.Product, g.Connection, g.Operation, g.Resource = true, "", "getSource", "s"
	for _, tc := range []struct {
		name, id string
		v        domain.ProductCall
	}{
		{"getSource", "s", domain.ProductCall{Path: map[string]string{"sourceId": "other"}}},
		{"getSource", "s", domain.ProductCall{Query: map[string]string{"knowledgeSpaceId": "other"}}},
		{"getSource", "s", domain.ProductCall{Payload: domain.Object{}}},
		{"getSource", "bad%2fpath", domain.ProductCall{}},
		{"createSource", "", domain.ProductCall{Idempotency: "bad\r\nvalue"}},
		{"createSource", "", domain.ProductCall{Images: "abcd"}},
		{"createSource", "", domain.ProductCall{Payload: domain.Object{"knowledgeSpaceId": "wrong"}}},
		{"getNamespaceSourcePreview", "", domain.ProductCall{Path: map[string]string{"jobId": ".."}}},
		{"getDocumentProcessingTask", "id", domain.ProductCall{}},
		{"createQuery", "", domain.ProductCall{}},
		{"listSources", "", domain.ProductCall{Query: map[string]string{"q": strings.Repeat("a", (16<<10)-1)}}},
		{"retrieveEvidence", "", domain.ProductCall{Images: strings.Repeat("a", (6<<10)+1)}},
	} {
		g.Operation, g.Resource = tc.name, tc.id
		if _, err := c.ProductJSON(t.Context(), g, tc.v); err == nil || calls.Load() != 0 {
			t.Fatal(tc.name, err)
		}
	}
	g.Operation = "listSources"
	got, err := c.ProductJSON(t.Context(), g, domain.ProductCall{Query: map[string]string{"q": strings.Repeat("a", (16<<10)-2)}})
	if err != nil || calls.Load() != 1 || got != nil {
		t.Fatal(got, err, calls.Load())
	}
}

func TestProductJSONReplies(t *testing.T) {
	const rejected = `{"failure":{"code":"DOCUMENT_COMPILATION_FAILED","category":"conflict","message":"do not forward","trace_id":"ref-4","retry_policy":"manual"},"violations":[{"code":"bad_field","path":["sources",0],"input":"sensitive"},{"limit":"maxToolCalls","limitValue":1,"estimatedValue":3},{"limit":"timeoutMs","limitValue":true,"estimatedValue":3}]}`
	for _, tc := range []struct {
		status      int
		media, body string
		want        error
	}{
		{200, "text/html", `{}`, domain.ErrRetrieval},
		{200, "application/json", `{}{}`, domain.ErrRetrieval},
		{200, "application/json", strings.Repeat(" ", 1024) + "1", domain.ErrRetrieval},
		{302, "application/json", `{}`, domain.ErrRetrieval},
		{404, "text/html", "missing", domain.ErrRetrieval},
		{404, "application/json", `{}`, domain.SpaceRejection(404)},
		{422, "application/problem+json", rejected, domain.SpaceRejection(422)},
		{503, "text/plain", "", domain.SpaceRejection(503)},
		{500, "application/json", rejected, domain.ErrRetrieval},
	} {
		c, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.media)
			w.Header().Set("Location", "/moved")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}, time.Second)
		c.ProductLimit = 1024
		g.Product, g.Connection, g.Operation = true, "", "listSources"
		got, err := c.ProductJSON(t.Context(), g, domain.ProductCall{})
		if got != nil || !errors.Is(err, tc.want) {
			t.Fatalf("HTTP %d: %v %v", tc.status, got, err)
		}
		if tc.body == rejected {
			var e *domain.ProductFailure
			if !errors.As(err, &e) || e.Details["traceId"] != "ref-4" || e.Details["retryPolicy"] != "manual" || tc.status == 422 && len(e.Violations) != 2 {
				t.Fatal(err, e)
			}
			b, _ := json.Marshal(e)
			if strings.Contains(string(b), "do not forward") || strings.Contains(string(b), "sensitive") {
				t.Fatal(string(b))
			}
		}
	}
	c, g := knowledgeReader(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, time.Second)
	g.Product, g.Connection, g.Operation = true, "", "listSources"
	c.ProductTimeout = 20 * time.Millisecond
	if _, err := c.ProductJSON(t.Context(), g, domain.ProductCall{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
func TestProductFileRequests(t *testing.T) {
	const content = "body\x00\xff"
	var calls atomic.Int32
	paths := make(chan string, 2)
	client, g := knowledgeReader(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer short-lived" || r.Header.Get("X-Trace-Id") != "trace" || r.Method != "POST" || r.ContentLength <= 0 {
			t.Error("wrong file headers")
		}
		if r.Header.Get("Content-Type") == "application/octet-stream" {
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != content || int64(len(content)) != r.ContentLength {
				t.Error("binary", err)
			}
		} else {
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, err := reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			b, err := io.ReadAll(part)
			if err != nil || part.FormName() != "file" || part.FileName() != "原文.txt" || part.Header.Get("Content-Type") != "text/plain" || string(b) != content {
				t.Error("multipart", err)
			}
			if _, err := reader.NextPart(); err != io.EOF {
				t.Error("extra part")
			}
		}
		paths <- r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}, time.Second)
	g.Product, g.Connection = true, ""
	file := domain.SpaceUpload{Filename: "原文.txt", ContentType: "text/plain", Body: []byte(content)}
	for _, item := range []struct{ op, resource, path string }{
		{"createDocument", "", "/prefix/knowledge-spaces/" + g.Space + "/documents"},
		{"uploadSmallFile", "one", "/prefix/upload-sessions/one/small-file?knowledgeSpaceId=" + g.Space},
	} {
		g.Operation, g.Resource = item.op, item.resource
		got, err := client.ProductJSON(t.Context(), g, domain.ProductCall{Upload: &file})
		if err != nil || got.(domain.Object)["ok"] != true {
			t.Fatal(got, err)
		}
		if path := <-paths; path != item.path {
			t.Fatal(path)
		}
	}
	g.Operation, g.Resource = "createDocument", ""
	for _, bad := range []domain.ProductCall{
		{Upload: &domain.SpaceUpload{Filename: "name\n", ContentType: "text/plain", Body: file.Body}},
		{Upload: &domain.SpaceUpload{Body: make([]byte, (15<<20)+1)}},
		{Upload: &file, Query: map[string]string{"knowledgeSpaceId": "other"}},
		{Upload: &file, Payload: domain.Object{}},
		{Upload: &domain.SpaceUpload{}},
		{Payload: domain.Object{}},
	} {
		if _, err := client.ProductJSON(t.Context(), g, bad); err == nil {
			t.Fatal("invalid file accepted")
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
