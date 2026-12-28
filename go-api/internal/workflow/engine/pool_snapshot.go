package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

var ErrSnapshot = errors.New("invalid variable pool snapshot")

type savedPool struct {
	Nodes []string                            `json:"node_ids"`
	Vars  map[string]map[string]savedVariable `json:"variable_dictionary"`
}

type savedVariable struct {
	Type        Kind            `json:"value_type"`
	Value       json.RawMessage `json:"value"`
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Selector    Selector        `json:"selector"`
	Files       [][]any         `json:"file_paths,omitempty"`
}

// Snapshot is the explicit, private checkpoint format. Unlike ordinary event
// JSON this includes secret values. It must never be sent to a client or log.
func (p *Pool) Snapshot() ([]byte, error) {
	p.mu.RLock()
	nodes := slices.Sorted(maps.Keys(p.nodes))
	values := maps.Clone(p.values)
	p.mu.RUnlock()
	if nodes == nil {
		nodes = []string{}
	}
	snapshot := savedPool{Nodes: nodes, Vars: map[string]map[string]savedVariable{}}
	for k, v := range values {
		if snapshot.Vars[k[0]] == nil {
			snapshot.Vars[k[0]] = map[string]savedVariable{}
		}
		data := v.value.data
		entry := savedVariable{Type: v.value.kind, Value: json.RawMessage(v.value.order.scalar(data, true, false)), ID: v.id, Name: v.name, Description: v.description, Selector: Selector{k[0], k[1]}}
		if v.value.kind != FileKind && v.value.kind != ArrayFile {
			collectPaths(data, nil, &entry.Files)
		}
		snapshot.Vars[k[0]][k[1]] = entry
	}
	return json.Marshal(snapshot)
}

func collectPaths(data any, path []any, paths *[][]any) {
	switch x := data.(type) {
	case File:
		*paths = append(*paths, slices.Clone(path))
	case []any:
		for i, item := range x {
			collectPaths(item, append(path, i), paths)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			collectPaths(x[k], append(path, k), paths)
		}
	}
}

func restoreFile(raw any) (File, error) {
	if f, ok := raw.(File); ok {
		return f, f.validate()
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return File{}, ErrType
	}
	b, err := json.Marshal(obj)
	var f File
	if err != nil || json.Unmarshal(b, &f) != nil {
		return File{}, ErrType
	}
	return f, nil
}

func restorePath(data any, path []any) error {
	if len(path) == 0 || len(path) > 128 {
		return ErrSnapshot
	}
	for i, part := range path {
		var next any
		switch x := data.(type) {
		case []any:
			n, ok := part.(json.Number)
			if !ok {
				return ErrSnapshot
			}
			index, err := n.Int64()
			if err != nil || index < 0 || index >= int64(len(x)) {
				return ErrSnapshot
			}
			next = x[index]
			if i == len(path)-1 {
				f, err := restoreFile(next)
				if err != nil {
					return ErrSnapshot
				}
				x[index] = f
			}
		case map[string]any:
			key, ok := part.(string)
			if !ok {
				return ErrSnapshot
			}
			next = x[key]
			if i == len(path)-1 {
				f, err := restoreFile(next)
				if err != nil {
					return ErrSnapshot
				}
				x[key] = f
			}
		default:
			return ErrSnapshot
		}
		data = next
	}
	return nil
}

// DecodeValue restores files only at explicitly typed locations. It never
// guesses a file from an identity field in untrusted model output.
func DecodeValue(kind Kind, b []byte) (Value, error) {
	return decodeValue(kind, b, nil)
}

func decodeValue(kind Kind, b []byte, files [][]any) (Value, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	data, order, err := decodeOrdered(d, 0)
	if err != nil || !json.Valid(b) {
		return Value{}, ErrType
	}
	switch kind {
	case FileKind:
		f, err := restoreFile(data)
		if err != nil {
			return Value{}, err
		}
		data = f
	case ArrayFile:
		values, ok := data.([]any)
		if !ok {
			return Value{}, ErrType
		}
		for i, v := range values {
			file, err := restoreFile(v)
			if err != nil {
				return Value{}, err
			}
			values[i] = file
		}
	}
	if len(files) > 0 && kind != ArrayAny && kind != ArrayObject && kind != Object {
		return Value{}, ErrSnapshot
	}
	for _, path := range files {
		if err := restorePath(data, path); err != nil {
			return Value{}, err
		}
	}
	var v Value
	if kind == "" {
		v, err = NewValue(data)
	} else {
		v, err = Typed(kind, data)
	}
	if kind != FileKind && kind != ArrayFile {
		v.order = order
	}
	return v, err
}

func RestorePool(b []byte) (*Pool, error) {
	var s savedPool
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if !json.Valid(b) || d.Decode(&s) != nil || s.Vars == nil {
		return nil, ErrSnapshot
	}
	p := NewPool(s.Nodes...)
	for _, node := range slices.Sorted(maps.Keys(s.Vars)) {
		vars := s.Vars[node]
		if vars == nil {
			return nil, ErrSnapshot
		}
		for _, key := range slices.Sorted(maps.Keys(vars)) {
			saved := vars[key]
			if saved.Type == "" || len(saved.Selector) != 2 || saved.Selector[0] != node || saved.Selector[1] != key {
				return nil, ErrSnapshot
			}
			value, err := decodeValue(saved.Type, saved.Value, saved.Files)
			if err != nil {
				return nil, ErrSnapshot
			}
			if _, err = p.Apply(Write{Selector: saved.Selector, Value: value, ID: saved.ID, Name: saved.Name, Description: saved.Description}); err != nil {
				return nil, ErrSnapshot
			}
		}
	}
	return p, nil
}
