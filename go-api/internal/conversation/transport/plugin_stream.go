package transport

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
)

// Even a blocking app result travels as one framed event. The daemon
// expects the four-byte preamble followed by ten header bytes and JSON.
type pluginStream struct {
	w http.ResponseWriter
}

func (s pluginStream) send(data any) error {
	return s.frame(data, "")
}

func (s pluginStream) frame(data any, message string) error {
	b, err := json.Marshal(struct {
		Data  any    `json:"data"`
		Error string `json:"error"`
	}{data, message})
	if err != nil {
		return err
	}
	if len(b) > math.MaxUint32 {
		return errors.New("plugin event too large")
	}
	var head [14]byte
	head[0] = 0xf
	binary.LittleEndian.PutUint16(head[2:], 10)
	binary.LittleEndian.PutUint32(head[4:], uint32(len(b)))
	if s.w.Header().Get("Content-Type") == "" {
		s.w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	}
	for _, part := range [][]byte{head[:], b} {
		n, err := s.w.Write(part)
		if err != nil {
			return err
		}
		if n != len(part) {
			return io.ErrShortWrite
		}
	}
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}
