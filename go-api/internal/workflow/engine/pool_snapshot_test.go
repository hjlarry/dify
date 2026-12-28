package engine_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestPoolSnapshot(t *testing.T) {
	p := engine.NewPool("loop", "start")
	secret, err := engine.Typed(engine.Secret, "checkpoint-only")
	if err != nil {
		t.Fatal(err)
	}
	put(t, p, engine.Selector{"env", "key"}, secret)
	put(t, p, engine.Selector{"start", "count"}, json.Number("9007199254740993"))
	put(t, p, engine.Selector{"start", "float"}, 1.0)
	file := engine.File{Type: "document", TransferMethod: "tool_file", Reference: "f1", Filename: "memo.txt", URL: "https://example.test/temporary"}
	raw, _ := json.Marshal(file)
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		t.Fatal("file payload")
	}
	path := engine.Selector{"loop", "items"}
	put(t, p, path, []any{obj, []any{map[string]any{"file": file}}, file, nil})
	encoded, err := p.Snapshot()
	if err != nil || bytes.Contains(encoded, []byte("temporary")) || !bytes.Contains(encoded, []byte(`"file_paths":[[1,0,"file"],[2]]`)) {
		t.Fatal("invalid file references", err)
	}
	next, err := engine.RestorePool(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Render("{{#env.key#}}").Sensitive() || next.Render("{{#env.key#}}").Text() != secret.Text() {
		t.Fatal("lost secret type")
	}
	mixed := next.ByPrefix("loop")["items"].([]any)
	file.URL = ""
	if _, ok := mixed[0].(map[string]any); !ok || mixed[1].([]any)[0].(map[string]any)["file"] != file || mixed[2] != file || mixed[3] != nil {
		t.Fatal("file positions")
	}
	b, err := next.Snapshot()
	if err != nil || !bytes.Equal(b, encoded) {
		t.Fatal("non-deterministic checkpoint", err)
	}
	if !reflect.DeepEqual(next.ByPrefix("start"), p.ByPrefix("start")) {
		t.Fatal("numeric types changed")
	}
	child := next.Fork()
	changes, err := child.Apply(engine.Write{Selector: path, Value: value(t, nil)})
	if err != nil || next.Propagate(child, changes[0], false) {
		t.Fatal("node ownership lost")
	}
	for _, bad := range []string{
		"null", "{}", string(encoded) + "{}",
		strings.Replace(string(encoded), `[1,0,"file"]`, `[4,0,"file"]`, 1),
		strings.Replace(string(encoded), `[1,0,"file"]`, `[1,0,"no"]`, 1),
		strings.Replace(string(encoded), `[1,0,"file"]`, `["1",0,"file"]`, 1),
		strings.Replace(string(encoded), `["env","key"]`, `["sys","key"]`, 1),
		strings.Replace(string(encoded), `"value_type":"float"`, `"value_type":"string"`, 1),
	} {
		if got, err := engine.RestorePool([]byte(bad)); !errors.Is(err, engine.ErrSnapshot) || got != nil {
			t.Fatal("corrupt snapshot was accepted")
		}
	}
}
