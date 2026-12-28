package engine_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func put(t *testing.T, p *engine.Pool, path engine.Selector, v any) {
	t.Helper()
	if err := p.Set(path, v); err != nil {
		t.Fatal(err)
	}
}

func TestVariablePoolSelectors(t *testing.T) {
	p := engine.NewPool("start")
	file := engine.File{Type: "document", TransferMethod: "remote_url", RemoteURL: "https://example.test/document.txt", Filename: "doc.txt", Extension: ".txt", Size: 17}
	secret, err := engine.Typed(engine.Secret, "secret-key-123")
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"user": map[string]any{"name": "Alice", "empty": nil, "score": 42, "items": []any{"x", "y"}}}
	put(t, p, engine.Selector{"start", "payload"}, payload)
	put(t, p, engine.Selector{"sys", "query"}, "hi")
	put(t, p, engine.Selector{"env", "password"}, secret)
	put(t, p, engine.Selector{"conversation", "open"}, false)
	put(t, p, engine.Selector{"start", "document"}, file)
	put(t, p, engine.Selector{"sys", "files"}, []engine.File{file})
	put(t, p, engine.Selector{"start", "sys.query"}, "local")
	for _, tc := range []struct {
		path string
		kind engine.Kind
		text string
	}{
		{"start.payload.user.name", engine.String, "Alice"},
		{"start.payload.user.empty", engine.Null, ""},
		{"start.payload.user.score", engine.Number, "42"},
		{"start.payload.user.items", engine.ArrayString, `["x", "y"]`},
		{"conversation.open", engine.Boolean, "False"},
		{"sys.files", engine.ArrayFile, ""},
		{"start.document.name", engine.String, "doc.txt"},
		{"start.document.size", engine.Integer, "17"},
		{"start.document.type", engine.String, "document"},
		{"start.document.url", engine.String, file.RemoteURL},
		{"start.document.transfer_method", engine.String, "remote_url"},
		{"start.document.extension", engine.String, ".txt"},
		{"start.document.mime_type", engine.Null, ""},
		{"start.document.related_id", engine.Null, ""},
	} {
		got, err := p.Require(strings.Split(tc.path, "."), tc.kind)
		if err != nil || !got.Present() || got.Text() != tc.text {
			t.Error(tc.path, got, err)
		}
	}
	for _, key := range []string{"start.payload.user.missing", "start.payload.user.empty.sub", "start.payload.user.items.0", "sys.files.0.name", "start.document.reference", "start.sys.query", "start", "sys.query.unknown"} {
		if v, ok := p.Get(strings.Split(key, ".")); ok || v.Present() {
			t.Error("unresolved", key, v)
		}
	}
	if v, _ := p.Get(engine.Selector{"start", "sys.query"}); v.Text() != "local" {
		t.Fatal("selector was re-split")
	}
	if _, err = p.Require(engine.Selector{"no", "item"}, engine.String); !errors.Is(err, engine.ErrMissing) {
		t.Fatal(err)
	}
	if _, err = p.Require(engine.Selector{"env", "password"}, engine.String); !errors.Is(err, engine.ErrType) || strings.Contains(err.Error(), secret.Text()) {
		t.Fatal("secret type mismatch")
	}
	if _, err = p.Require(nil, ""); !errors.Is(err, engine.ErrSelector) {
		t.Fatal(err)
	}
	if err = p.Set(engine.Selector{"n", "a", "nested"}, 1); !errors.Is(err, engine.ErrSelector) {
		t.Fatal(err)
	}
	if _, ok := p.Variable(engine.Selector{"start", "payload", "user"}); ok {
		t.Fatal("unexpected nested binding")
	}
	parts := p.Render("{{#start.payload.user.name#}}={{#env.password#}}/{{#sys.query#}}{{#sys.query#}}/{{#start.payload.user.empty#}}/{{#no.field#}}")
	if !parts.Sensitive() || parts.Text() != "Alice=secret-key-123/hihi//no.field" || parts.Log() != "Alice=secret************23/hihi//no.field" {
		t.Fatal("incorrect substitution")
	}
	if p.Render("sys.query").Text() != "hi" || p.Render("{{#sys.files.0#}}").Text() != "{{#sys.files.0#}}" {
		t.Fatal("literal handling")
	}
	if p.Render("{{#sys.files#}}").Markdown() != file.Markdown() {
		t.Fatal("file interpolation")
	}
	p.Remove(engine.Selector{"start", "document", "name"})
	if _, ok := p.Get(engine.Selector{"start", "document"}); ok {
		t.Fatal("remove")
	}
	p.Remove(engine.Selector{"start"})
	if len(p.ByPrefix("start")) != 0 || p.ByPrefix("sys")["query"] != "hi" {
		t.Fatal("prefix removal")
	}
}

func TestVariableScopeIsolation(t *testing.T) {
	root := engine.NewPool("start", "loop", "iteration")
	path := engine.Selector{"conversation", "value"}
	changes, err := root.Apply(engine.Write{ID: "conversation-id", Selector: path, Name: "counter", Value: value(t, 0)})
	if err != nil {
		t.Fatal(err)
	}
	metadata := changes[0].Write()
	if metadata.Name != "counter" || metadata.ID != "conversation-id" {
		t.Fatal("metadata changed")
	}
	node := engine.Selector{"loop", "round"}
	put(t, root, node, 1)
	input := []map[string]any{{"name": "original"}}
	put(t, root, engine.Selector{"start", "data"}, input)
	input[0]["name"] = "input mutation"
	if _, err = root.Apply(engine.Write{Selector: path, Value: value(t, 10)}, engine.Write{Selector: engine.Selector{"bad"}, Value: value(t, 1)}); !errors.Is(err, engine.ErrSelector) {
		t.Fatal(err)
	}
	if root.ByPrefix("conversation")["value"] != int64(0) {
		t.Fatal("partial write")
	}
	var wg sync.WaitGroup
	for i := range 48 {
		wg.Go(func() {
			child := root.Fork("child")
			if err := child.Set(path, i+1); err != nil {
				t.Error(err)
				return
			}
			h := child.Flatten("start")
			h["data"].([]any)[0].(map[string]any)["name"] = "mutated"
			if child.ByPrefix("conversation")["value"] != int64(i+1) {
				t.Error("sibling changed a binding")
			}
			if v, ok := child.Get(engine.Selector{"start", "data"}); !ok || v.Text() != `[{"name": "original"}]` {
				t.Error("escaped mutable value")
			}
			if err := child.Set(engine.Selector{"child", "index"}, fmt.Sprint(i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, ok := root.Get(engine.Selector{"child", "index"}); ok || root.ByPrefix("conversation")["value"] != int64(0) {
		t.Fatal("parent mutation")
	}
	iteration := root.Fork("child")
	inner := iteration.Fork("inner")
	if iteration.Propagate(inner, changes[0], true) {
		t.Fatal("inherited change acquired local identity")
	}
	metadata.Value = value(t, 5)
	writes, err := inner.Apply(engine.Write{Selector: path, Value: value(t, 3)}, metadata, engine.Write{Selector: node, Value: value(t, 2)}, engine.Write{Selector: engine.Selector{"new", "x"}, Value: value(t, 42)})
	if err != nil {
		t.Fatal(err)
	}
	if iteration.Propagate(inner, writes[0], true) || iteration.Propagate(inner, writes[3], true) {
		t.Fatal("stale or newly created binding escaped")
	}
	if !iteration.Propagate(inner, writes[1], true) || !root.Propagate(iteration, writes[1], false) {
		t.Fatal("nested write did not reach conversation")
	}
	if !iteration.Propagate(inner, writes[2], true) || root.Propagate(iteration, writes[2], false) {
		t.Fatal("loop writes must stop at an iteration boundary")
	}
	updated, _ := root.Variable(path)
	if updated.ID != "conversation-id" || updated.Value.Text() != "5" || root.ByPrefix("loop")["round"] != int64(1) {
		t.Fatal("wrong parent result")
	}
	if !slices.Equal(updated.Selector, path) {
		t.Fatal("selector")
	}
	updated.Selector[0] = "other"
	if _, ok := root.Variable(path); !ok {
		t.Fatal("mutable binding returned")
	}
}
