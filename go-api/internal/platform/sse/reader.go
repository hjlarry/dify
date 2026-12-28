package sse

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

var ErrFrameLimit = errors.New("SSE frame exceeds limit")

type Frame struct {
	ID, Event string
	Data      []byte
}

// Reader yields only complete frames carrying data. The ID belongs to the
// individual frame. The consumer advances its cursor after acknowledging it.
type Reader struct {
	lines *bufio.Scanner
	limit int
}

func NewReader(r io.Reader, maxBytes int) *Reader {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	scanner := bufio.NewScanner(r)
	scanner.Split(scanLine)
	scanner.Buffer(make([]byte, min(maxBytes+2, 8192)), maxBytes+2)
	return &Reader{lines: scanner, limit: maxBytes}
}

// SSE accepts CRLF, LF and CR, including split terminators.
func scanLine(b []byte, eof bool) (int, []byte, error) {
	i := bytes.IndexAny(b, "\r\n")
	if i < 0 {
		if eof {
			return len(b), nil, nil
		}
		return 0, nil, nil
	}
	n := i + 1
	if b[i] == '\r' {
		if n == len(b) && !eof {
			return 0, nil, nil
		}
		if n < len(b) && b[n] == '\n' {
			n++
		}
	}
	return n, b[:i], nil
}

func (r *Reader) Next() (Frame, error) {
	var f Frame
	seen := false
	for r.lines.Scan() {
		line := r.lines.Text()
		if len(line) > r.limit {
			return Frame{}, ErrFrameLimit
		}
		if line == "" {
			if seen {
				return f, nil
			}
			f = Frame{}
			continue
		}
		field, v, _ := strings.Cut(line, ":")
		v = strings.TrimPrefix(v, " ")
		switch field {
		case "data":
			if len(f.Data)+len(v) > r.limit || seen && len(f.Data)+len(v) == r.limit {
				return Frame{}, ErrFrameLimit
			}
			if seen {
				f.Data = append(f.Data, '\n')
			}
			seen = true
			f.Data = append(f.Data, v...)
		case "event":
			f.Event = v
		case "id":
			if !strings.ContainsRune(v, 0) {
				f.ID = v
			}
		}
	}
	if err := r.lines.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return Frame{}, ErrFrameLimit
		}
		return Frame{}, err
	}
	return Frame{}, io.EOF
}
