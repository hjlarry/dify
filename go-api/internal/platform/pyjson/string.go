// Package pyjson preserves the Python JSON spelling used in persisted identifiers.
package pyjson

import (
	"strings"
	"unicode/utf16"
)

// Quote appends a string as json.dumps with ensure_ascii=True.
func Quote(out *strings.Builder, s string) {
	quote(out, s, true)
}

func quote(out *strings.Builder, s string, ascii bool) {
	const digits = "0123456789abcdef"
	escape := func(r rune) {
		out.WriteString(`\u`)
		for i := 12; i >= 0; i -= 4 {
			out.WriteByte(digits[(r>>i)&15])
		}
	}
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			switch {
			case !ascii && r >= 32:
				out.WriteRune(r)
			case r >= 32 && r < 127:
				out.WriteByte(byte(r))
			case r <= 0xffff:
				escape(r)
			default:
				a, b := utf16.EncodeRune(r)
				escape(a)
				escape(b)
			}
		}
	}
	out.WriteByte('"')
}

// Repr quotes a string for workflow authoring prompts and diagnostics.
func Repr(s string) string {
	quote := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		quote = "\""
	}
	return quote + strings.NewReplacer("\\", "\\\\", quote, "\\"+quote, "\n", "\\n", "\t", "\\t", "\r", "\\r").Replace(s) + quote
}
