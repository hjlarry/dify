package pyjson

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Ordered renders persisted JSON using json.loads / json.dumps separators,
// string escaping and number formatting. Only top-level keys are eligible
// for omission. Invalid stored text is returned unchanged.
func Ordered(raw, omitPrefix string) (string, bool) {
	if !json.Valid([]byte(raw)) {
		return raw, false
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var out strings.Builder
	removed, err := renderOrdered(d, &out, omitPrefix, 0)
	if err != nil {
		return raw, false
	}
	// A lone UTF-16 code unit has no UTF-8 representation. The reference
	// keeps the stored text rather than replacing it with U+FFFD.
	if !removed && strings.ContainsRune(out.String(), '\uFFFD') && unpaired(raw) {
		return raw, false
	}
	return out.String(), removed
}

func renderOrdered(d *json.Decoder, out *strings.Builder, omitPrefix string, depth int) (bool, error) {
	if depth > 990 {
		return false, errors.New("JSON nesting exceeds serialization depth")
	}
	token, err := d.Token()
	if err != nil {
		return false, err
	}
	removed := false
	switch token {
	case json.Delim('{'):
		keys := []string{}
		values := make(map[string]string)
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return false, err
			}
			k := key.(string)
			if omitPrefix != "" && strings.HasPrefix(k, omitPrefix) {
				var skip json.RawMessage
				if err = d.Decode(&skip); err != nil {
					return false, err
				}
				removed = true
				continue
			}
			var value strings.Builder
			if _, err = renderOrdered(d, &value, "", depth+1); err != nil {
				return false, err
			}
			if _, ok := values[k]; !ok {
				keys = append(keys, k)
			}
			values[k] = value.String()
		}
		out.WriteByte('{')
		for i, k := range keys {
			if i != 0 {
				out.WriteString(", ")
			}
			quote(out, k, false)
			out.WriteString(": ")
			out.WriteString(values[k])
		}
		out.WriteByte('}')
	case json.Delim('['):
		out.WriteByte('[')
		for i := 0; d.More(); i++ {
			if i != 0 {
				out.WriteString(", ")
			}
			if _, err := renderOrdered(d, out, "", depth+1); err != nil {
				return false, err
			}
		}
		out.WriteByte(']')
	default:
		return false, writeSorted(out, token, false, false)
	}
	_, err = d.Token()
	return removed, err
}

// The input has already passed json.Valid. Skip escaped backslashes and
// paired surrogates, including pairs next to a literal replacement rune.
func unpaired(raw string) bool {
	for i := 0; i+5 < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		v, _ := strconv.ParseUint(raw[i+2:i+6], 16, 16)
		i += 5
		if v < 0xd800 || v > 0xdfff {
			continue
		}
		if v >= 0xdc00 || i+6 >= len(raw) || raw[i+1:i+3] != `\u` {
			return true
		}
		low, _ := strconv.ParseUint(raw[i+3:i+7], 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return true
		}
		i += 6
	}
	return false
}
