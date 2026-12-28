package engine_test

import (
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"testing"
)

func TestSchemaObjectOrder(t *testing.T) {
	layout := engine.ObjectLayout{Keys: []string{"z", "missing", "z", "b"}, Children: map[string]engine.ObjectLayout{"z": {Keys: []string{"n", "i"}}}}
	v, err := engine.OrderedObjects([]engine.Fields{{"b": 2, "e": 3, "a": 4, "z": []engine.Fields{{"i": 0, "n": "one"}}}}, layout)
	if err != nil {
		t.Fatal(err)
	}
	layout.Keys[0] = "changed"
	const want = "- {'z': [{'n': 'one', 'i': 0}], 'b': 2, 'a': 4, 'e': 3}"
	if got := v.Markdown(); got != want {
		t.Fatal(got)
	}
	empty, err := engine.OrderedObjects(nil, layout)
	if err != nil || empty.Kind() != engine.ArrayObject || empty.Markdown() != "" {
		t.Fatal(empty, err)
	}
}
