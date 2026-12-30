package dsl

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func exampleToolPackage(id string, body []byte) ToolExport {
	return ToolExport{Definition: domain.PackagedTool{ProviderID: id, Name: "find", Label: "Lookup", Icon: map[string]string{"content": "a", "background": "b"}, Parameters: []map[string]string{{"name": "q", "description": "Query", "form": "llm"}}, Labels: []string{"search"}}, Content: bytes.NewReader(body), Size: int64(len(body))}
}

func TestWorkflowToolPackage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	const first = "3f7b5576-eacf-495e-a397-bf7ac1d859db"
	const second = "c259836e-ded4-4ab3-9b29-84a3e7cbea35"
	doc, assets, store, l := sampleAppPackage(t, 2)
	l.Tools = 2
	pack := func(tools ...ToolExport) []byte {
		t.Helper()
		var buf bytes.Buffer
		if err := l.WriteAppPackage(t.Context(), &buf, doc, assets, store, tools...); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	read := func(data []byte) (*AppArchive, error) {
		app, _, err := l.ReadPackage(t.Context(), bytes.NewReader(data), int64(len(data)))
		return app, err
	}
	child := pack()
	parent := pack(exampleToolPackage(first, child), exampleToolPackage(second, child))
	app, err := read(parent)
	if err != nil || len(app.Tools) != 2 || app.Tools[1].ProviderID != second || app.Tools[0].Parameters[0]["form"] != "llm" {
		t.Fatal(err)
	}
	for i := range app.Tools {
		nested, err := l.OpenWorkflowTool(t.Context(), app, i)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err = nested.CopyAsset(&out, nested.Assets.Agents["agent_1"].Files[0].ID); err != nil || out.String() != "File content" {
			t.Fatal(err)
		}
		if err = nested.Close(); err != nil {
			t.Fatal(err)
		}
	}
	app.Tools[0].SHA = app.Tools[0].SHA[:63] + "x"
	if _, err = l.OpenWorkflowTool(t.Context(), app, 0); err == nil {
		t.Fatal("changed digest")
	}
	if _, err = read(pack(exampleToolPackage(first, parent))); err == nil {
		t.Fatal("tools inside tools")
	}
	doc.Version = "0.9.0"
	future := pack()
	if _, err = read(pack(exampleToolPackage(first, child))); err == nil {
		t.Fatal("future root")
	}
	doc.Version = domain.DSLVersion
	if _, err = read(pack(exampleToolPackage(first, future))); err == nil {
		t.Fatal("future child")
	}
	chat, err := Pack([]byte("kind: app\napp: {mode: chat, name: Demo}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = read(pack(exampleToolPackage(first, chat))); err == nil {
		t.Fatal("chat tool")
	}
	var buf bytes.Buffer
	if err = l.WriteAppPackage(t.Context(), &buf, doc, assets, store, exampleToolPackage(first, child), exampleToolPackage(first, child)); err == nil {
		t.Fatal("duplicate provider")
	}
	compressed, err := Pack(append([]byte("kind: app\napp: {mode: workflow, name: Demo}\n#"), bytes.Repeat([]byte("a"), 60000)...))
	if err != nil {
		t.Fatal(err)
	}
	both := pack(exampleToolPackage(first, compressed), exampleToolPackage(second, compressed))
	l.Bytes = 90000
	if _, err = read(compressed); err != nil {
		t.Fatal(err)
	}
	if _, err = read(pack(exampleToolPackage(first, compressed))); err != nil {
		t.Fatal(err)
	}
	if _, err = read(both); !errors.Is(err, ErrAgentSize) {
		t.Fatal(err)
	}
	l.Tools = 1
	if _, err = read(parent); !errors.Is(err, ErrAgentSize) {
		t.Fatal(err)
	}
	if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
		t.Fatal(err, list)
	}
}
