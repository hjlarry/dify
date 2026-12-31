// Package dsl handles the portable document carried by console and file imports.
// Input is untrusted. Never include YAML source lines in an error response.
package dsl

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

const MaxSize = 10 << 20

var (
	ErrSize = errtext.New("File size exceeds the limit of 10MB")
	ErrYAML = errtext.New("Invalid YAML format: content must be a mapping")
)

// Decode accepts a single JSON-compatible YAML mapping and keeps the numeric
// distinction between 1 and 1.0 used by workflow variables and draft hashes.
func Decode(raw []byte, dst any) error {
	if len(raw) > MaxSize {
		return ErrSize
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil || dec.Decode(new(any)) != io.EOF {
		return ErrYAML
	}
	return decodeObject(obj, dst)
}

func decodeObject(obj map[string]any, dst any) error {
	v, err := convert(obj, 0)
	if err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ErrYAML
	}
	if len(b) > 4*MaxSize {
		return ErrSize
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(dst) != nil {
		return ErrYAML
	}
	return nil
}

// Encode uses JSON field names even for embedded application objects. Preserve
// literal strings such as "on" and numeric ids when read back by PyYAML.
func Encode(src any) ([]byte, error) {
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	v, err := convert(m, 0)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err = enc.Encode(v); err != nil {
		return nil, err
	}
	if err = enc.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxSize {
		return nil, ErrSize
	}
	return buf.Bytes(), nil
}

func convert(v any, depth int) (any, error) {
	if depth > 128 {
		return nil, ErrYAML
	}
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			val, err := convert(y, depth+1)
			if err != nil {
				return nil, err
			}
			x[k] = val
		}
	case []any:
		for i, y := range x {
			val, err := convert(y, depth+1)
			if err != nil {
				return nil, err
			}
			x[i] = val
		}
	case map[any]any:
		return nil, ErrYAML
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 {
			return x.Format(time.DateOnly), nil
		}
		return x.Format(time.RFC3339Nano), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, ErrYAML
		}
		s := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return json.Number(s), nil
	case json.Number:
		s := string(x)
		tag := "!!int"
		if strings.ContainsAny(s, ".eE") {
			tag = "!!float"
			if pos := strings.IndexAny(s, "eE"); pos > 0 {
				mantissa, exponent := s[:pos], s[pos+1:]
				if !strings.Contains(mantissa, ".") {
					mantissa += ".0"
				}
				if !strings.HasPrefix(exponent, "+") && !strings.HasPrefix(exponent, "-") {
					exponent = "+" + exponent
				}
				s = mantissa + "e" + exponent
			}
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: s}, nil
	}
	return v, nil
}
