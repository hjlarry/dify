package adapter

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

func TestTraceExportResponses(t *testing.T) {
	var requests, parts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-protobuf" || r.Header.Get("x-langfuse-ingestion-version") != "4" || r.Header.Get("Authorization") != "Basic test" {
			t.Error("wrong request")
		}
		raw, err := io.ReadAll(r.Body)
		payload := &collector.ExportTraceServiceRequest{}
		if err != nil || proto.Unmarshal(raw, payload) != nil || len(payload.ResourceSpans) != 1 || len(payload.ResourceSpans[0].ScopeSpans[0].Spans) < 1 {
			t.Error("invalid protobuf")
			return
		}
		switch path := strings.TrimPrefix(r.URL.Path, "/"); path {
		case "parts":
			if parts.Add(1) > 1 {
				w.WriteHeader(503)
			}
		case "drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		case "redirect":
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
		case "unexpected":
			t.Error("followed redirect")
		case "ok", "partial", "broken":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = fmt.Fprint(w, map[string]string{"ok": `{"partialSuccess":{"rejectedSpans":"0"}}`, "partial": `{"partialSuccess":{"rejectedSpans":"1"}}`, "broken": `{"broken":true}`}[path])
		case "protobuf":
			data, _ := proto.Marshal(&collector.ExportTraceServiceResponse{PartialSuccess: &collector.ExportTracePartialSuccess{RejectedSpans: 2}})
			_, _ = w.Write(data)
		case "huge":
			_, _ = io.WriteString(w, strings.Repeat(" ", (1<<20)+1))
		default:
			code, _ := strconv.Atoi(path)
			w.WriteHeader(code)
		}
	}))
	defer server.Close()
	client := NewTraceExporter()
	send := func(path string, tree domain.TraceTree) domain.TraceExportResult {
		return client.Export(t.Context(), "langfuse", telemetry.Destination{Endpoint: server.URL + "/" + path, Headers: map[string]string{"Authorization": "Basic test"}}, "https://example.com/project/id", tree)
	}
	if r := send("200", exampleTrace()); r.Outcome != domain.TraceRejected || requests.Load() != 0 {
		t.Fatal("loopback", r)
	}
	client.client.Transport = server.Client().Transport
	for want, paths := range map[domain.ExportOutcome][]string{
		domain.TraceAcknowledged: {"200", "204", "ok"},
		domain.TraceUncertain:    {"broken", "partial", "protobuf", "drop", "huge"},
		domain.TraceRejected:     {"400", "401", "501", "redirect"},
		domain.TraceRetryable:    {"408", "425", "429", "502", "503"},
	} {
		for _, path := range paths {
			got := send(path, exampleTrace())
			if got.Outcome != want || (want == domain.TraceAcknowledged) != (got.TraceURL != "") {
				t.Error(path, want, got)
			}
		}
	}
	large := exampleTrace()
	large.Spans[0].Inputs = strings.Repeat("a", maxTraceRequest)
	if r := send("parts", large); r.Outcome != domain.TraceUncertain || parts.Load() != 2 {
		t.Fatal("partial delivery", r, parts.Load())
	}
	server.Close()
	if r := send("200", exampleTrace()); r.Outcome != domain.TraceRetryable {
		t.Fatal("unreachable", r)
	}
}
