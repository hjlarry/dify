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
