package engine_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func value(t *testing.T, raw any) engine.Value {
	t.Helper()
	v, err := engine.NewValue(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVariableTypesAndRendering(t *testing.T) {
	for _, tc := range []struct {
		input               any
		kind                engine.Kind
		text, log, markdown string
	}{
		{nil, engine.Null, "", "", ""},
		{true, engine.Boolean, "True", "True", "True"},
		{1, engine.Integer, "1", "1", "1"},
		{json.Number("9007199254740993"), engine.Integer, "9007199254740993", "9007199254740993", "9007199254740993"},
		{1.0, engine.Float, "1.0", "1.0", "1.0"},
		{1e-6, engine.Float, "1e-06", "1e-06", "1e-06"},
		{"test", engine.String, "test", "test", "test"},
		{[]any{}, engine.ArrayAny, "", "[]", ""},
		{[]any{nil}, engine.ArrayAny, "[None]", "[None]", "- None"},
		{[]any{1, nil, true}, engine.ArrayAny, "[1, None, True]", "[1, None, True]", "- 1\n- None\n- True"},
		{[]any{1, 2.0}, engine.ArrayNumber, "[1, 2.0]", "[1, 2.0]", "- 1\n- 2.0"},
		{[]bool{true, false}, engine.ArrayBoolean, "[True, False]", "[True, False]", "- True\n- False"},
		{[]string{"你", "<test>"}, engine.ArrayString, `["你", "<test>"]`, "['你', '<test>']", "- 你\n- <test>"},
		{[]map[string]any{{"key": "É"}}, engine.ArrayObject, `[{"key": "É"}]`, "[{'key': 'É'}]", "- {'key': 'É'}"},
		{[][]int{{1}, {2}}, engine.ArrayAny, "[[1], [2]]", "[[1], [2]]", "- [1]\n- [2]"},
		{map[string]any{"user": map[string]any{"name": "兰"}}, engine.Object, `{"user": {"name": "兰"}}`, "{\n  \"user\": {\n    \"name\": \"兰\"\n  }\n}", "{\n  \"user\": {\n    \"name\": \"兰\"\n  }\n}"},
	} {
		v := value(t, tc.input)
		if v.Kind() != tc.kind || v.Text() != tc.text || v.Log() != tc.log || v.Markdown() != tc.markdown {
			t.Errorf("%v => %s %q %q %q", tc.input, v.Kind(), v.Text(), v.Log(), v.Markdown())
		}
	}
	for _, k := range []engine.Kind{engine.ArrayFile, engine.ArrayNumber, engine.ArrayObject, engine.ArrayString, engine.ArrayBoolean} {
		v, err := engine.Typed(k, []any{})
		if err != nil || v.Kind() != k || v.Text() != "" {
			t.Fatal(k, err)
		}
	}
	for _, tc := range []struct {
		kind engine.Kind
		raw  any
	}{
		{engine.Boolean, 1}, {engine.Integer, 1.1}, {engine.Number, "2"}, {engine.Number, true}, {engine.Secret, 1}, {engine.String, nil},
		{engine.ArrayNumber, []any{1, "two"}}, {engine.ArrayBoolean, []any{true, 0}}, {engine.FileKind, map[string]any{"dify_model_identity": "__dify__file__"}},
	} {
		if _, err := engine.Typed(tc.kind, tc.raw); !errors.Is(err, engine.ErrType) {
			t.Fatal(tc, err)
		}
	}
	cycle := map[string]any{}
	cycle["self"] = cycle
	for _, raw := range []any{math.NaN(), math.Inf(-1), json.Number("invalid"), []byte("opaque"), make(chan int), cycle, map[int]string{1: "x"}} {
		if _, err := engine.NewValue(raw); !errors.Is(err, engine.ErrType) {
			t.Fatalf("invalid type %T: %v", raw, err)
		}
	}
	secret, err := engine.Typed(engine.Secret, "example-1234")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(secret)
	if err != nil || strings.Contains(string(b)+fmt.Sprintf("%v %#v", secret, secret), secret.Text()) || secret.Log() != "exampl************34" || secret.Text() != "example-1234" {
		t.Fatal("unmasked secret")
	}
}

func TestFileRef(t *testing.T) {
	f := engine.File{Type: "image", TransferMethod: "local_file", Reference: "dify-file-ref:eyJyZWNvcmRfaWQiOiJyLTEifQ==", Filename: "照片.png", URL: "https://example.test/temporary"}
	raw, err := json.Marshal(f)
	if err != nil || strings.Contains(string(raw), "temporary") {
		t.Fatal("URL in stored reference", err)
	}
	var got engine.File
	if json.Unmarshal(raw, &got) != nil || got.RelatedID() != "r-1" || got.Link() != "" {
		t.Fatal("unreadable reference")
	}
	v := value(t, f)
	if v.Kind() != engine.FileKind || v.Markdown() != "![照片.png](https://example.test/temporary)" || v.Log() != "" || v.Text() != "" {
		t.Fatal("file rendering")
	}
	files := value(t, []engine.File{f, f})
	if files.Kind() != engine.ArrayFile || files.Text() != "" || files.Markdown() != v.Markdown()+"\n"+v.Markdown() {
		t.Fatal("files rendering")
	}
	var ordinary map[string]any
	if json.Unmarshal(raw, &ordinary) != nil || value(t, ordinary).Kind() != engine.Object {
		t.Fatal("inferred file from object")
	}
	for _, bad := range []engine.File{{Type: "document", TransferMethod: "local_file"}, {Type: "image", TransferMethod: "remote_url", RemoteURL: "file:/a"}, {Type: "unknown"}} {
		if _, err := engine.NewValue(bad); !errors.Is(err, engine.ErrType) {
			t.Fatal("invalid file accepted")
		}
	}
}
