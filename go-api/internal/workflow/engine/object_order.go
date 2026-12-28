package engine

import (
	"encoding/json"
	"slices"
)

// fieldOrder is a sparse immutable companion to a decoded value. Most
// values need no extra state. It preserves ordered object rendering without
// exposing mutable wrapper types to executors or changing stored JSON.
type fieldOrder struct {
	keys     []string
	children map[any]*fieldOrder
}

func (o *fieldOrder) child(key any) *fieldOrder {
	if o == nil {
		return nil
	}
	return o.children[key]
}

func (o *fieldOrder) set(key any, child *fieldOrder) {
	if child == nil {
		delete(o.children, key)
		return
	}
	if o.children == nil {
		o.children = map[any]*fieldOrder{}
	}
	o.children[key] = child
}

func decodeOrdered(d *json.Decoder, depth int) (any, *fieldOrder, error) {
	if depth > 128 {
		return nil, nil, ErrType
	}
	token, err := d.Token()
	if err != nil {
		return nil, nil, err
	}
	var order fieldOrder
	var value any
	switch token {
	case json.Delim('{'):
		obj := Fields{}
		for d.More() {
			token, err := d.Token()
			name, ok := token.(string)
			if err != nil || !ok {
				return nil, nil, ErrType
			}
			v, child, err := decodeOrdered(d, depth+1)
			if err != nil {
				return nil, nil, err
			}
			if _, exists := obj[name]; !exists {
				order.keys = append(order.keys, name)
			}
			obj[name] = v
			order.set(name, child)
		}
		if slices.IsSorted(order.keys) {
			order.keys = nil
		}
		value = obj
	case json.Delim('['):
		items := []any{}
		for d.More() {
			v, child, err := decodeOrdered(d, depth+1)
			if err != nil {
				return nil, nil, err
			}
			order.set(len(items), child)
			items = append(items, v)
		}
		value = items
	default:
		return token, nil, nil
	}
	if _, err = d.Token(); err != nil {
		return nil, nil, err
	}
	if len(order.keys) == 0 && len(order.children) == 0 {
		return value, nil, nil
	}
	return value, &order, nil
}

// ObjectLayout records the field order declared by a host schema. Child
// layouts apply equally to an object or to each element of an object array.
type ObjectLayout struct {
	Keys     []string
	Children map[string]ObjectLayout
}

// OrderedObjects retains the schema order in templates, including when
// optional fields are omitted. Extra fields are kept in stable key order.
func OrderedObjects(rows []Fields, layout ObjectLayout) (Value, error) {
	v, err := Typed(ArrayObject, rows)
	if err != nil {
		return Value{}, err
	}
	v.order = layout.order(v.data)
	return v, nil
}

func (layout ObjectLayout) order(raw any) *fieldOrder {
	var o fieldOrder
	switch x := raw.(type) {
	case []any:
		for i, item := range x {
			o.set(i, layout.order(item))
		}
	case Fields:
		for _, k := range layout.Keys {
			if _, ok := x[k]; ok && !slices.Contains(o.keys, k) {
				o.keys = append(o.keys, k)
			}
		}
		if len(o.keys) < len(x) {
			start := len(o.keys)
			for k := range x {
				if !slices.Contains(o.keys[:start], k) {
					o.keys = append(o.keys, k)
				}
			}
			slices.Sort(o.keys[start:])
		}
		if slices.IsSorted(o.keys) {
			o.keys = nil
		}
		for k, child := range layout.Children {
			o.set(k, child.order(x[k]))
		}
	}
	if len(o.keys) == 0 && len(o.children) == 0 {
		return nil
	}
	return &o
}
