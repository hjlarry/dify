package sse

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSSEWriterFrames(t *testing.T) {
	rec := httptest.NewRecorder()
	w, err := NewWriter(rec)
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if err := w.WriteData(map[string]any{"event": "workflow_started", "workflow_run_id": "run-1"}); err != nil {
		t.Fatalf("WriteData: %v", err)
	}
	if err := w.WritePing(); err != nil {
		t.Fatalf("WritePing: %v", err)
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	out := rec.Body.String()
	if !strings.Contains(out, "data: {\"event\":\"workflow_started\",\"workflow_run_id\":\"run-1\"}\n\n") {
		t.Fatalf("missing expected data frame in %q", out)
	}
	if !strings.Contains(out, "event: ping\n\n") {
		t.Fatalf("missing expected ping frame in %q", out)
	}
}
