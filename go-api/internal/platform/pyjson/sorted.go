package pyjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// SortedASCII appends json.dumps(value,sort_keys=True) for a decoded
// JSON value. UseNumber preserves the distinction between 1 and 1.0.
func SortedASCII(out *strings.Builder, value any) error {
	return writeSorted(out, value, false, true)
}

// CompactSorted is the compact UTF-8 spelling used by Python idempotency
// records. Normalize typed payloads to JSON before sorting their keys.
func CompactSorted(value any) (string, error) {
	return compactSorted(value, false)
}

// CompactASCII matches json.dumps(value, sort_keys=True, separators=(',', ':'))
// with the default Unicode escaping used by the sandbox event ledger.
func CompactASCII(value any) (string, error) {
	return compactSorted(value, true)
}

func compactSorted(value any, ascii bool) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err = d.Decode(&v); err != nil {
		return "", err
	}
	var out strings.Builder
	if err = writeSorted(&out, v, true, ascii); err != nil {
		return "", err
	}
	return out.String(), nil
}

func writeSorted(out *strings.Builder, value any, compact, ascii bool) error {
	comma, colon := ", ", ": "
	if compact {
		comma, colon = ",", ":"
	}
	switch v := value.(type) {
	case map[string]any:
		out.WriteByte('{')
		for i, k := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				out.WriteString(comma)
			}
			quote(out, k, ascii)
			out.WriteString(colon)
			if err := writeSorted(out, v[k], compact, ascii); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case []any:
		out.WriteByte('[')
		for i, part := range v {
			if i > 0 {
				out.WriteString(comma)
			}
			if err := writeSorted(out, part, compact, ascii); err != nil {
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
		quote(out, v, ascii)
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case nil:
		out.WriteString("null")
	default:
		return errors.New("expected a decoded JSON value")
	}
	return nil
}
