package engine_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestOrderedObjectRenderingAcrossRestore(t *testing.T) {
	raw := []byte(`{"rows":[{"title":"攻略","content":"one","metadata":{"z":3,"a":1}},{"b":2,"a":1}],"fields":{"z":4,"a":2,"z":7}}`)
	v, err := engine.DecodeValue(engine.Object, raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Text(); got != `{"rows": [{"title": "攻略", "content": "one", "metadata": {"z": 3, "a": 1}}, {"b": 2, "a": 1}], "fields": {"z": 7, "a": 2}}` {
		t.Fatal(got)
	}
	first, err := json.Marshal(v)
	if err != nil || !bytes.Contains(first, []byte(`"title":"攻略","content":"one"`)) {
		t.Fatal(string(first), err)
	}
	pool := engine.NewPool("s")
	put(t, pool, engine.Selector{"s", "data"}, v)
	for i := range 2 {
		rows, ok := pool.Get(engine.Selector{"s", "data", "rows"})
		if !ok || rows.Markdown() != "- {'title': '攻略', 'content': 'one', 'metadata': {'z': 3, 'a': 1}}\n- {'b': 2, 'a': 1}" {
			t.Fatal(i, rows.Markdown())
		}
		if text := pool.Render("{{#s.data.fields#}}").Text(); text != `{"z": 7, "a": 2}` {
			t.Fatal(text)
		}
		data, err := pool.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		pool, err = engine.RestorePool(data)
		if err != nil {
			t.Fatal(err)
		}
	}
}
