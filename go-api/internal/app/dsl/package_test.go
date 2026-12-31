package dsl

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDocument(t *testing.T) {
	source := []byte("version: 0.7.0\napp: {mode: workflow, name: 工作流}\nconfig: &a {n: 1.0, k: 9007199254740993, id: '123', value: 'on', id2: '01', t: 1.5, ok: true}\ncopy: *a\n")
	var doc map[string]any
	if err := Decode(source, &doc); err != nil {
		t.Fatal(err)
	}
	cfg := doc["copy"].(map[string]any)
	if cfg["n"] != json.Number("1.0") || cfg["k"] != json.Number("9007199254740993") || cfg["value"] != "on" || cfg["ok"] != true {
		t.Fatal(cfg)
	}
	body, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := Decode(body, &got); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(doc)
	b, _ := json.Marshal(got)
	if !bytes.Equal(a, b) {
		t.Fatalf("%s => %s", a, b)
	}
	for _, bad := range []string{"", "test", "---\n- invalid\n", "app: x\napp: y", "a: b\n---\nb: c", "arr: &a [*a]", "a: .nan", "a: .Inf", "a: " + strings.Repeat("[", 150) + strings.Repeat("]", 150)} {
		if err := Decode([]byte(bad), &got); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if err := Decode(make([]byte, MaxSize+1), &got); err != ErrSize {
		t.Fatal(err)
	}
}

func TestPackage(t *testing.T) {
	body := []byte("version: 0.7.0\nkind: app\napp: {mode: workflow, name: Example}\n")
	raw, err := Pack(body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unpack(raw)
	if err != nil || !bytes.Equal(body, got) {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		name          string
		version, size int
		digest        []byte
		valid         bool
	}{
		{"legacy.yml", 1, len(body), body, true}, {"app.yaml", 2, len(body), body, true}, {"app.yaml", 2, len(body), []byte("other"), false},
		{"../app.yaml", 2, len(body), body, false}, {"app.yaml", 3, len(body), body, false}, {"manifest.yaml", 2, len(body), body, false}, {"app.yaml", 2, 1, body, false},
	} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		h, _ := z.Create("manifest.yaml")
		_, _ = fmt.Fprintf(h, "format: dify.app\nformat_version: %d\napps:\n- path: %s\n  size: %d\n  sha256: %s\n", tc.version, tc.name, tc.size, describe(tc.name, tc.digest).SHA)
		a, _ := z.Create(tc.name)
		_, _ = a.Write(body)
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := Unpack(buf.Bytes())
		if tc.valid != (err == nil) || tc.valid && !bytes.Equal(body, got) {
			t.Fatalf("case %d: %q %v", i, got, err)
		}
	}
	if _, err := Unpack(raw[:len(raw)/2]); err == nil {
		t.Fatal("accepted truncated package")
	}
}
