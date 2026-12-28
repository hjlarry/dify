package engine

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Text is for model/tool input, Markdown for answers and Log for traces.
// Formatting or marshaling a Value implicitly always uses the safe variant.
func (v Value) Text() string     { return v.render(textMode) }
func (v Value) Markdown() string { return v.render(markdownMode) }
func (v Value) Log() string      { return v.render(logMode) }
func (v Value) String() string   { return v.Log() }
func (v Value) GoString() string { return v.Log() }

// Diagnostic uses Graphon's str(value) representation in validation messages,
// including quotes around strings nested in lists and dictionaries.
func (v Value) Diagnostic() string {
	if v.Sensitive() || v.kind == FileKind || v.kind == ArrayFile {
		return v.Log()
	}
	return v.order.scalar(v.data, false, false)
}

func (v Value) MarshalJSON() ([]byte, error) {
	if !v.Present() {
		return nil, ErrMissing
	}
	data := v.data
	if v.Sensitive() {
		data = v.Log()
	} else if v.order != nil {
		data = json.RawMessage(v.order.scalar(data, true, false))
	}
	return json.Marshal(struct {
		Kind  Kind `json:"value_type"`
		Value any  `json:"value"`
	}{v.kind, data})
}

type renderMode uint8

const (
	textMode renderMode = iota
	logMode
	markdownMode
)

func (v Value) render(mode renderMode) string {
	switch v.kind {
	case "", Null:
		return ""
	case Secret:
		s := v.data.(string)
		if mode != logMode || s == "" {
			return s
		}
		r := []rune(s)
		if len(r) <= 8 {
			return strings.Repeat("*", 20)
		}
		return string(r[:6]) + strings.Repeat("*", 12) + string(r[len(r)-2:])
	case FileKind:
		if mode == markdownMode {
			return v.data.(File).Markdown()
		}
		return ""
	case Object:
		return v.order.formatJSON(v.data, mode != textMode)
	}
	if !v.kind.Array() {
		return v.order.scalar(v.data, false, false)
	}
	items := v.data.([]any)
	if mode == markdownMode {
		lines := make([]string, len(items))
		for i, x := range items {
			if f, ok := x.(File); ok {
				lines[i] = f.Markdown()
			} else {
				lines[i] = "- " + v.order.child(i).scalar(x, false, false)
			}
		}
		return strings.Join(lines, "\n")
	}
	if v.kind == ArrayFile || len(items) == 0 && mode == textMode {
		return ""
	}
	if mode == textMode && (v.kind == ArrayString || v.kind == ArrayObject) {
		return v.order.formatJSON(items, false)
	}
	return v.order.scalar(items, false, false)
}

func floatText(n float64) string {
	if a := math.Abs(n); a > 0 && (a < 0.0001 || a >= 1e16) {
		return strconv.FormatFloat(n, 'e', -1, 64)
	}
	s := strconv.FormatFloat(n, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func quoteJSON(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

func quoteString(s string) string {
	quote := '\''
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteRune(quote)
	for _, r := range s {
		switch r {
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		case '\\', quote:
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			if unicode.IsPrint(r) {
				b.WriteRune(r)
			} else if r < 256 {
				b.WriteString("\\x")
				if r < 16 {
					b.WriteByte('0')
				}
				b.WriteString(strconv.FormatInt(int64(r), 16))
			} else {
				v := strconv.QuoteRune(r)
				b.WriteString(v[1 : len(v)-1])
			}
		}
	}
	b.WriteRune(quote)
	return b.String()
}

// Python's str(list) and json.dumps use different spelling and quoting.
func (o *fieldOrder) scalar(v any, jsonMode, nested bool) string {
	switch x := v.(type) {
	case nil:
		if jsonMode {
			return "null"
		}
		return "None"
	case bool:
		if jsonMode {
			return strconv.FormatBool(x)
		}
		if x {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	case float64:
		return floatText(x)
	case File:
		raw, _ := json.Marshal(x)
		return string(raw)
	case string:
		if jsonMode {
			return quoteJSON(x)
		}
		if nested {
			return quoteString(x)
		}
		return x
	case map[string]any:
		fields := make([]string, 0, len(x))
		var keys []string
		if o != nil {
			keys = o.keys
		}
		if len(keys) == 0 {
			keys = slices.Sorted(maps.Keys(x))
		}
		for _, k := range keys {
			fields = append(fields, o.scalar(k, jsonMode, true)+": "+o.child(k).scalar(x[k], jsonMode, true))
		}
		return "{" + strings.Join(fields, ", ") + "}"
	case []any:
		values := make([]string, len(x))
		for i, item := range x {
			values[i] = o.child(i).scalar(item, jsonMode, true)
		}
		return "[" + strings.Join(values, ", ") + "]"
	}
	return ""
}

func (o *fieldOrder) formatJSON(v any, pretty bool) string {
	s := o.scalar(v, true, true)
	if !pretty {
		return s
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(s), "", "  "); err != nil {
		return s
	}
	return out.String()
}

type Parts []Value

func (parts Parts) Sensitive() bool {
	return slices.ContainsFunc(parts, Value.Sensitive)
}
func (parts Parts) Text() string     { return parts.render(textMode) }
func (parts Parts) Log() string      { return parts.render(logMode) }
func (parts Parts) Markdown() string { return parts.render(markdownMode) }
func (parts Parts) render(mode renderMode) string {
	var b strings.Builder
	for _, v := range parts {
		b.WriteString(v.render(mode))
	}
	return b.String()
}

// ObjectText renders a response using its declared output order. Python
// workflow tools preserve the top-level order when constructing their text.
func ObjectText(values Fields, order []string) (string, error) {
	if len(values) != len(order) {
		return "", ErrType
	}
	keys := map[string]bool{}
	parts := make([]string, 0, len(order))
	for _, key := range order {
		item, ok := values[key]
		if !ok || keys[key] {
			return "", ErrType
		}
		keys[key] = true
		v, err := NewValue(item)
		if err != nil {
			return "", err
		}
		parts = append(parts, quoteJSON(key)+": "+v.order.scalar(v.data, true, true))
	}
	return "{" + strings.Join(parts, ", ") + "}", nil
}
