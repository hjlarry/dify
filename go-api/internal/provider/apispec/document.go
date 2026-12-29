// Package apispec converts OpenAPI and Swagger documents to Dify API tool bundles.
package apispec

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

var ErrSchema = errors.New("invalid API tool schema")

// The editor lists paths and properties in document order. At execution
// time the first requestBody media type also determines the encoder.
type object struct {
	names  []string
	fields map[string]any
}

func (o object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.names {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		value, err := json.Marshal(o.fields[k])
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
func (o *object) set(k string, v any) {
	if o.fields == nil {
		o.fields = map[string]any{}
	}
	if _, ok := o.fields[k]; !ok {
		o.names = append(o.names, k)
	}
	o.fields[k] = v
}
func (o object) copy() object {
	var out object
	for _, k := range o.names {
		out.set(k, o.fields[k])
	}
	return out
}
func (o object) child(k string) object {
	val, _ := o.fields[k].(object)
	return val
}
func (o object) list(k string) []any {
	val, _ := o.fields[k].([]any)
	return val
}
func (o object) text(k string) string {
	val, _ := o.fields[k].(string)
	return val
}

func decode(data string) (object, error) {
	decoder := yaml.NewDecoder(strings.NewReader(data))
	var root, extra yaml.Node
	if decoder.Decode(&root) != nil || len(root.Content) != 1 || decoder.Decode(&extra) != io.EOF {
		return object{}, ErrSchema
	}
	// Bound expanded aliases, including cyclic YAML anchors.
	budget := 8 << 20
	value, err := readNode(root.Content[0], 0, &budget)
	doc, ok := value.(object)
	if err != nil || !ok {
		return object{}, ErrSchema
	}
	return doc, nil
}

func readNode(n *yaml.Node, depth int, remaining *int) (any, error) {
	if n == nil {
		return nil, ErrSchema
	}
	*remaining -= 32 + len(n.Value)
	if depth > 96 || *remaining < 0 {
		return nil, ErrSchema
	}
	switch n.Kind {
	case yaml.MappingNode:
		var fields object
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			*remaining -= len(key.Value)
			if key.Kind != yaml.ScalarNode {
				return nil, ErrSchema
			}
			value, err := readNode(n.Content[i+1], depth+1, remaining)
			if err != nil {
				return nil, err
			}
			if key.ShortTag() == "!!merge" {
				base, ok := value.(object)
				if !ok {
					return nil, ErrSchema
				}
				for _, name := range base.names {
					if _, has := fields.fields[name]; !has {
						fields.set(name, base.fields[name])
					}
				}
			} else {
				fields.set(key.Value, value)
			}
		}
		return fields, nil
	case yaml.SequenceNode:
		items := make([]any, len(n.Content))
		for i, v := range n.Content {
			var err error
			items[i], err = readNode(v, depth+1, remaining)
			if err != nil {
				return nil, err
			}
		}
		return items, nil
	case yaml.ScalarNode:
		if n.ShortTag() == "!!timestamp" {
			return n.Value, nil
		}
		var v any
		if err := n.Decode(&v); err != nil {
			return nil, ErrSchema
		}
		return v, nil
	case yaml.AliasNode:
		return readNode(n.Alias, depth+1, remaining)
	}
	return nil, ErrSchema
}

// References stay local. Resolve only the parameter, body and allOf layers
// that are materialized into the release's stored operation.
func (doc object) resolve(v object) (object, error) {
	if _, present := v.fields["$ref"]; !present {
		return v, nil
	}
	path, ok := strings.CutPrefix(v.text("$ref"), "#/")
	if !ok {
		return object{}, ErrSchema
	}
	target := doc
	for _, name := range strings.Split(path, "/") {
		name = strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
		target, ok = target.fields[name].(object)
		if !ok {
			return object{}, ErrSchema
		}
	}
	return target, nil
}
