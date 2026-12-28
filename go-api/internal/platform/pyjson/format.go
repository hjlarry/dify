package pyjson

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Format keeps Python’s separator spacing and original property order.
func Format(raw []byte, ascii bool) string {
	var buffer bytes.Buffer
	if json.Compact(&buffer, raw) != nil {
		return string(raw)
	}
	data := buffer.Bytes()
	var out strings.Builder
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case ':', ',':
			out.WriteByte(data[i])
			out.WriteByte(' ')
		case '"':
			start := i
			for i++; data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			if ascii {
				var value string
				_ = json.Unmarshal(data[start:i+1], &value)
				Quote(&out, value)
			} else {
				out.Write(data[start : i+1])
			}
		default:
			out.WriteByte(data[i])
		}
	}
	return out.String()
}
