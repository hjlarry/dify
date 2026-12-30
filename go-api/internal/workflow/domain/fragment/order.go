package fragment

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
)

// The editor truncates lists of selectors and outputs. Keep object order
// from the draft so the same references survive those limits in Studio.
type fieldOrder struct {
	names  []string
	fields map[string]fieldOrder
	items  []fieldOrder
}

func (o fieldOrder) keys(m Object) []string {
	if len(o.names) == 0 {
		return slices.Sorted(maps.Keys(m))
	}
	keys := make([]string, 0, len(m))
	for _, name := range o.names {
		if _, ok := m[name]; ok {
			keys = append(keys, name)
		}
	}
	if len(keys) != len(m) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if _, ok := o.fields[k]; !ok {
				keys = append(keys, k)
			}
		}
	}
	return keys
}
func (o fieldOrder) item(i int) fieldOrder {
	if i < len(o.items) {
		return o.items[i]
	}
	return fieldOrder{}
}

func readOrder(d *json.Decoder) (fieldOrder, error) {
	var order fieldOrder
	token, err := d.Token()
	if err != nil {
		return order, err
	}
	switch token {
	case json.Delim('{'):
		order.fields = map[string]fieldOrder{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return order, err
			}
			key := k.(string)
			if _, ok := order.fields[key]; !ok {
				order.names = append(order.names, key)
			}
			child, err := readOrder(d)
			if err != nil {
				return order, err
			}
			order.fields[key] = child
		}
	case json.Delim('['):
		for d.More() {
			item, err := readOrder(d)
			if err != nil {
				return order, err
			}
			order.items = append(order.items, item)
		}
	default:
		return order, nil
	}
	_, err = d.Token()
	return order, err
}

func (n *Node) UnmarshalJSON(data []byte) error {
	type wire Node
	if err := decode(data, (*wire)(n)); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	order, err := readOrder(d)
	if err != nil {
		return err
	}
	n.order = order.fields["data"]
	return nil
}

func (o fieldOrder) patch(change fieldOrder) fieldOrder {
	if len(change.names) == 0 {
		return o
	}
	result := fieldOrder{names: slices.Clone(o.names), fields: maps.Clone(o.fields)}
	if result.fields == nil {
		result.fields = map[string]fieldOrder{}
	}
	for _, key := range change.names {
		child := change.fields[key]
		if old, ok := o.fields[key]; !ok {
			result.names = append(result.names, key)
		} else if key != "outputs" && child.fields != nil && old.fields != nil {
			child = old.patch(child)
		}
		result.fields[key] = child
	}
	return result
}

func (op Operation) nodeOrder() fieldOrder {
	if op.Kind == "node" {
		return op.order
	}
	if len(op.Fields) == 0 {
		return fieldOrder{}
	}
	fields := fieldOrder{fields: map[string]fieldOrder{}}
	for _, f := range op.Fields {
		fields.names = append(fields.names, f.Name)
		fields.fields[f.Name] = fieldOrder{}
	}
	if op.Kind == "llm" {
		return fieldOrder{fields: map[string]fieldOrder{"structured_output": {fields: map[string]fieldOrder{"schema": {fields: map[string]fieldOrder{"properties": fields}}}}}}
	}
	return fieldOrder{fields: map[string]fieldOrder{"outputs": fields}}
}
