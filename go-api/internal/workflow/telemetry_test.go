package workflow_test

import (
	"bytes"
	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	spanpb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestQueuedWorkflowTrace(t *testing.T) {
	for _, k := range []string{"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_HEADERS", "OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_TRACES_COMPRESSION"} {
		t.Setenv(k, "")
	}
	c, s := executionHost(t)
	req := runRequest(t, c, echoGraph)
	req.Inputs = engine.Fields{"text": "private-question"}
	req.Trace = "external-trace"
	received := make(chan *otlp.ExportTraceServiceRequest, 8)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		batch := &otlp.ExportTraceServiceRequest{}
		if err != nil || proto.Unmarshal(data, batch) != nil || bytes.Contains(data, []byte("private-")) || bytes.Contains(data, []byte(req.Target.User)) {
			t.Error("bad batch, raw visitor or payload")
		}
		received <- batch
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	start := func(name string) *telemetry.Provider {
		p, err := telemetry.New(t.Context(), telemetry.Config{Enabled: true, Service: name, Sample: 1, Endpoint: collector.URL + "/v1/traces", Protocol: "http", Delay: time.Minute, Timeout: 3 * time.Second, Capacity: 32, Batch: 16}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	api := start("api")
	var job domain.Execution
	mux := http.NewServeMux()
	mux.HandleFunc("POST /workflows/run", func(w http.ResponseWriter, r *http.Request) {
		var err error
		job, err = s.Submit(r.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(202)
	})
	api.HTTP(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/workflows/run", nil))
	api.Close()
	if job.TraceParent == "" {
		t.Fatal("no durable parent")
	}
	s.Telemetry = start("worker")
	row := executeJob(t, s, job)
	s.Telemetry.Close()
	if row.Status != "succeeded" || len(received) != 2 {
		t.Fatal(row.Status, len(received))
	}
	groups := map[string][]*spanpb.Span{}
	for range 2 {
		b := <-received
		for _, r := range b.ResourceSpans {
			for _, scope := range r.ScopeSpans {
				for _, span := range scope.Spans {
					groups[span.Name] = append(groups[span.Name], span)
				}
			}
		}
	}
	if len(groups["POST /workflows/run"]) != 1 || len(groups["workflow.run"]) != 1 || len(groups["workflow.node"]) != 2 {
		t.Fatal(groups)
	}
	request, run := groups["POST /workflows/run"][0], groups["workflow.run"][0]
	if !bytes.Equal(request.TraceId, run.TraceId) || !bytes.Equal(request.SpanId, run.ParentSpanId) {
		t.Fatal("lost queued trace parent")
	}
	for _, n := range groups["workflow.node"] {
		if !bytes.Equal(n.ParentSpanId, run.SpanId) || !bytes.Equal(n.TraceId, run.TraceId) {
			t.Fatal("orphan node")
		}
		attrs := map[string]string{}
		for _, v := range n.Attributes {
			attrs[v.Key] = v.Value.GetStringValue()
		}
		if attrs["dify.status"] != "succeeded" || attrs["dify.trace.id"] != req.Trace || attrs["dify.workflow.run.id"] != row.Owner.Run || attrs["dify.node.id"] == "" {
			t.Fatal(attrs)
		}
	}
}
