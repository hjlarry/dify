package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestToolInputShapes(t *testing.T) {
	files := []engine.File{{Type: "image", TransferMethod: "local_file", Reference: "id"}}
	pool := engine.NewPool()
	if err := pool.Set(engine.Selector{"s", "files"}, files); err != nil {
		t.Fatal(err)
	}
	spec := ToolSpec{Params: engine.Fields{"file": engine.Fields{"type": "variable", "value": []any{"s", "files"}}, "missing": engine.Fields{"type": "variable", "value": []any{"s", "missing"}}, "object": `{"raw":4}`, "persisted": "obsolete", "enabled": "no", "dates": `{"start":"2025-01-01"}`}}
	rules := map[string]ToolParameter{"object": {Type: "object"}, "file": {Type: "file"}, "enabled": {Type: "boolean"}, "dates": {Type: "date-range"}, "missing": {Type: "string"}, "default": {Type: "string", Default: "ok"}}
	args, _, err := spec.values(pool, rules)
	if err != nil || args["file"] != files[0] || args["enabled"] != false || args["object"].(engine.Fields)["raw"] != json.Number("4") || args["dates"].(engine.Fields)["start"] != "2025-01-01" || args["persisted"] != nil || args["default"] != "ok" {
		t.Fatal(args, err)
	}
	if _, ok := args["missing"]; ok {
		t.Fatal("optional field sent")
	}
	rules["missing"] = ToolParameter{Required: true}
	if _, _, err := spec.values(pool, rules); err == nil {
		t.Fatal("missing required variable")
	}
	for typ, v := range (engine.Fields{"number": "abc", "file": []any{files[0], files[0]}, "object": "[1]", "array": "{}", "date": "2026-13-42", "date-range": engine.Fields{"end": "2026-01-01", "start": "2026-01-02"}}) {
		if _, err := (ToolParameter{Type: typ}).cast(v); err == nil {
			t.Error(typ, v)
		}
	}
}

func TestToolFileResultsAndIncompleteStream(t *testing.T) {
	files := &memoryFiles{}
	ref := engine.File{Type: "image", TransferMethod: "tool_file", Reference: "owner"}
	rt := ToolRuntime{Files: files, ResolveFile: func(ctx context.Context, doc engine.Fields) (engine.File, error) {
		if doc["tool_file_id"] != "owner" {
			return engine.File{}, errors.New("foreign file")
		}
		return ref, nil
	}}
	var chunks []string
	s := newToolStream(t.Context(), "tool", rt, func(c engine.Chunk) error {
		if c.Final {
			chunks = append(chunks, c.Selector[1])
		}
		return nil
	})
	for _, m := range []provider.ToolMessage{
		{Type: "link", Message: engine.Fields{"text": "https://example.test"}},
		{Type: "blob", Message: engine.Fields{"blob": []byte("hello")}, Meta: engine.Fields{"mimetype": "text/plain", "filename": "dir/file.txt"}},
		{Type: "image_link", Message: engine.Fields{"text": "https://example.test/image"}, Meta: engine.Fields{"tool_file_id": "owner"}},
		{Type: "variable", Message: engine.Fields{"variable_name": "count", "variable_value": json.Number("42")}},
		{Type: "variable", Message: engine.Fields{"variable_name": "next", "variable_value": "ok", "stream": true}},
	} {
		if err := s.accept(m); err != nil {
			t.Fatal(err)
		}
	}
	result, err := s.finish(engine.Result{})
	if err != nil || result.Outputs["text"] != "Link: https://example.test\n" || result.Outputs["count"] != json.Number("42") || result.Outputs["next"] != "ok" || files.stored != "file.txt text/plain hello" || !slices.Equal(chunks, []string{"text", "next"}) {
		t.Fatal(result, err, chunks, files.stored)
	}
	if array := result.Outputs["files"].(engine.Value).Raw().([]any); len(array) != 2 || array[1] != ref {
		t.Fatal(array)
	}
	if !reflect.DeepEqual(result.Outputs["json"], []any{engine.Fields{"data": []any{}}}) {
		t.Fatal(result.Outputs)
	}
	for _, m := range []provider.ToolMessage{
		{Type: "file", Meta: engine.Fields{"tool_file_id": "foreign"}},
		{Type: "variable", Message: engine.Fields{"variable_name": "a", "variable_value": 1, "stream": true}},
		{Type: "blob_chunk"}, {Type: "blob", Message: engine.Fields{"blob": "bad!"}}, {Type: "json", Message: engine.Fields{"json_object": 1}},
	} {
		if err := newToolStream(t.Context(), "tool", rt, nil).accept(m); err == nil {
			t.Fatal(m)
		}
	}
	stop := errors.New("stream canceled")
	if err := newToolStream(t.Context(), "tool", rt, func(engine.Chunk) error { return stop }).accept(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": "next"}}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
}

func TestPluginToolFileLinks(t *testing.T) {
	const id = "74fe3d2e-1ad6-445a-8c7f-e9f119caf4a9"
	ref := engine.FileReference(id)
	image := engine.File{Type: "image", TransferMethod: "tool_file", Reference: ref, Extension: ".png", Filename: "picture.png"}
	rt := ToolRuntime{ResolveFile: func(ctx context.Context, m engine.Fields) (engine.File, error) {
		if m["reference"] == ref || m["tool_file_id"] == id {
			return image, nil
		}
		return engine.File{}, provider.ErrMissing
	}}
	var sent []provider.ToolMessage
	link := "/files/tools/" + id + ".png"
	file := engine.Fields{"transfer_method": "tool_file", "reference": ref}
	args := engine.Fields{"file": file}
	calls := 0
	rt.Resolve = func(ctx context.Context, spec ToolSpec) (ToolBinding, error) {
		return ToolBinding{
			Parameters: map[string]ToolParameter{"file": {Type: "file", Required: true}, "flag": {Type: "boolean", Default: "false"}},
			Invoke: func(ctx context.Context, values engine.Fields, send func(provider.ToolMessage) error) (engine.Usage, error) {
				calls++
				if values["file"] != image || values["flag"] != false {
					t.Fatal(values)
				}
				for _, v := range []provider.ToolMessage{
					{Type: "file", Meta: engine.Fields{"file": file}},
					{Type: "image_link", Message: engine.Fields{"text": link + "?a=1"}},
					{Type: "binary_link", Message: engine.Fields{"text": "https://example.org/resource"}},
					{Type: "file", Meta: engine.Fields{"tool_file_id": "other"}},
				} {
					if err := send(v); err != nil {
						return engine.Usage{}, err
					}
				}
				return engine.Usage{}, nil
			},
		}, nil
	}
	emit := func(m provider.ToolMessage) error { sent = append(sent, m); return nil }
	if err := rt.InvokePlugin(t.Context(), ToolSpec{}, args, emit); err == nil || len(sent) != 3 || sent[0].Type != "image_link" || sent[0].Message["text"] != link || sent[0].Meta["file"] != nil || sent[1].Meta["tool_file_id"] != id || sent[2].Meta["tool_file_id"] != nil {
		t.Fatal(err, sent)
	}
	for _, args := range []engine.Fields{{}, {"file": engine.Fields{"reference": ref}}, {"file": engine.Fields{"transfer_method": "tool_file", "reference": "wrong"}}} {
		if err := rt.InvokePlugin(t.Context(), ToolSpec{}, args, emit); !errors.Is(err, provider.ErrInvalid) || calls != 1 {
			t.Fatal(err, calls)
		}
	}
}
