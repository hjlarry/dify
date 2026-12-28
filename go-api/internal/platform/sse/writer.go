package sse

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// ErrStreamingUnsupported is returned when the underlying ResponseWriter does not implement http.Flusher.
var ErrStreamingUnsupported = errors.New("sse: streaming unsupported")

// Writer emits Dify 1.21.1-compatible Server-Sent Event frames and flushes immediately.
type Writer struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

// NewWriter sets Dify 1.21.1 SSE headers and returns a flusher-backed Writer.
func NewWriter(w http.ResponseWriter) (*Writer, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, ErrStreamingUnsupported
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &Writer{w: w, flusher: flusher}, nil
}

// WriteData emits a standard Dify SSE JSON data frame (`data: <json>\n\n`).
func (s *Writer) WriteData(payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", b); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

// WritePing emits a Dify 1.21.1 SSE heartbeat frame (`event: ping\n\n`).
func (s *Writer) WritePing() error {
	if _, err := fmt.Fprint(s.w, "event: ping\n\n"); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}
