package sse

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestEventReader(t *testing.T) {
	for _, sep := range []string{"\n", "\r\n", "\r"} {
		lines := []string{"id: ignored", "event: ping", "", ": comment", "", "event: x", "id: cursor", "data: {", "data:   \"x\": 3}", "", "data:", "", "data: 2", "", "data: missing terminator", ""}
		r := NewReader(iotest.OneByteReader(strings.NewReader(strings.Join(lines, sep))), 64)
		f, err := r.Next()
		if err != nil || f.Event != "x" || f.ID != "cursor" || string(f.Data) != "{\n  \"x\": 3}" {
			t.Fatal(f, err)
		}
		f, err = r.Next()
		if err != nil || f.Event != "" || f.ID != "" || len(f.Data) != 0 {
			t.Fatal(f, err)
		}
		f, err = r.Next()
		if err != nil || string(f.Data) != "2" {
			t.Fatal(f, err)
		}
		if _, err = r.Next(); err != io.EOF {
			t.Fatal("partial frame", err)
		}
	}
	for _, value := range []string{"data: too long here\n\n", "data: 12345\ndata: 12345\ndata: 1\n\n"} {
		if _, err := NewReader(strings.NewReader(value), 12).Next(); !errors.Is(err, ErrFrameLimit) {
			t.Fatal(err)
		}
	}
}
