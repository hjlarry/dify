package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// GraphHash implements the persisted optimistic concurrency token. Python
// hashes json.dumps({"graph": graph}, sort_keys=True) with a "None" suffix.
// Features and variables are deliberately outside the editor's hash.
func GraphHash(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var graph map[string]any
	if err := dec.Decode(&graph); err != nil {
		return "", err
	}
	if graph == nil || dec.Decode(new(any)) != io.EOF {
		return "", errors.New("graph must be a single object")
	}
	var text strings.Builder
	text.WriteString(`{"graph": `)
	if err := canonical(&text, graph); err != nil {
		return "", err
	}
	text.WriteString("}None")
	sum := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(sum[:]), nil
}

func canonical(out *strings.Builder, value any) error {
	switch v := value.(type) {
	case map[string]any:
		out.WriteByte('{')
		for i, k := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				out.WriteString(", ")
			}
			quoted(out, k)
			out.WriteString(": ")
			if err := canonical(out, v[k]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, part := range v {
			if i > 0 {
				out.WriteString(", ")
			}
			if err := canonical(out, part); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case json.Number:
		s := v.String()
		if !strings.ContainsAny(s, ".Ee") {
			if s == "-0" {
				s = "0"
			}
			out.WriteString(s)
			return nil
		}
		f, err := v.Float64()
		if err != nil {
			return err
		}
		if a := math.Abs(f); a >= 1e16 || a != 0 && a < 1e-4 {
			out.WriteString(strconv.FormatFloat(f, 'e', -1, 64))
		} else {
			s = strconv.FormatFloat(f, 'f', -1, 64)
			out.WriteString(s)
			if !strings.Contains(s, ".") {
				out.WriteString(".0")
			}
		}
	case string:
		quoted(out, v)
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case nil:
		out.WriteString("null")
	}
	return nil
}

func quoted(out *strings.Builder, s string) {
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
