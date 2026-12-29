package sse

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ResponseRecorder.Flushed alone cannot distinguish the initial header flush
// from a flush after each complete frame.
type frameRecorder struct {
	*httptest.ResponseRecorder
	flushed []string
}

func (r *frameRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.flushed = append(r.flushed, r.Body.String())
	r.Body.Reset()
}

func (r *frameRecorder) takeFrame(t *testing.T) string {
	t.Helper()
	if len(r.flushed) != 1 || r.Body.Len() != 0 {
		t.Fatalf("expected one complete flush, got %d flushes and %d pending bytes", len(r.flushed), r.Body.Len())
	}
	frame := r.flushed[0]
	r.flushed = nil
	return frame
}

func TestSSEWriterFrames(t *testing.T) {
	for _, stream := range []string{"chat", "workflow"} {
		t.Run(stream, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "golden", "streams", stream+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var events []map[string]any
			if err := json.Unmarshal(raw, &events); err != nil {
				t.Fatal(err)
			}

			rec := &frameRecorder{ResponseRecorder: httptest.NewRecorder()}
			w, err := NewWriter(rec)
			if err != nil {
				t.Fatalf("NewWriter: %v", err)
			}
			if got := rec.takeFrame(t); got != "" || rec.Code != http.StatusOK {
				t.Fatalf("unexpected initial flush: status=%d body=%q", rec.Code, got)
			}

			sawUTF8 := false
			for i, event := range events {
				if err := w.WriteData(event); err != nil {
					t.Fatalf("WriteData[%d]: %v", i, err)
				}
				frame := rec.takeFrame(t)
				payload, prefix := strings.CutPrefix(frame, "data: ")
				payload, suffix := strings.CutSuffix(payload, "\n\n")
				if !prefix || !suffix || strings.ContainsAny(payload, "\r\n") {
					t.Fatalf("invalid frame %d: %q", i, frame)
				}
				var got map[string]any
				if err := json.Unmarshal([]byte(payload), &got); err != nil || !reflect.DeepEqual(got, event) {
					t.Fatalf("frame %d: got %q, want %+v (decode error: %v)", i, payload, event, err)
				}
				if strings.Contains(payload, `"你好\n"`) {
					sawUTF8 = true
				}
			}
			if !sawUTF8 {
				t.Fatal("expected UTF-8 text with a JSON-escaped newline")
			}
			if err := w.WritePing(); err != nil {
				t.Fatalf("WritePing: %v", err)
			}
			if got := rec.takeFrame(t); got != "event: ping\n\n" {
				t.Fatalf("invalid ping frame: %q", got)
			}

			response := rec.Result()
			if err := response.Body.Close(); err != nil {
				t.Fatal(err)
			}
			for header, want := range map[string]string{
				"Content-Type":      "text/event-stream; charset=utf-8",
				"Cache-Control":     "no-cache",
				"Connection":        "keep-alive",
				"X-Accel-Buffering": "no",
			} {
				if got := response.Header.Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}

func TestInspectorEventFrames(t *testing.T) {
	rec := &frameRecorder{ResponseRecorder: httptest.NewRecorder()}
	writer, err := NewWriter(rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.takeFrame(t)
	if writer.WriteEvent("node_changed\ndata: invalid", 1, nil) == nil {
		t.Fatal("multiline event name")
	}
	if err = writer.WriteEvent("node_changed", 3, "a\nb"); err != nil {
		t.Fatal(err)
	}
	if frame := rec.takeFrame(t); frame != "event: node_changed\nid: 3\ndata: \"a\\nb\"\n\n" {
		t.Fatal(frame)
	}
	if err = writer.KeepAlive(); err != nil {
		t.Fatal(err)
	}
	if frame := rec.takeFrame(t); frame != ":keepalive\n\n" {
		t.Fatal(frame)
	}
}
