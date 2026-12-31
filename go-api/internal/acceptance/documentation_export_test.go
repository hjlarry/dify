//go:build docinterop

package acceptance_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var updateDocumentation = flag.Bool("update-docs", false, "refresh the embedded release API descriptions")

func TestDocumentationExport(t *testing.T) {
	data, err := json.Marshal(retainedOperations(t))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	api := os.Getenv("REFERENCE_API")
	if !filepath.IsAbs(api) {
		t.Fatal("set REFERENCE_API to the absolute path of the pinned api checkout")
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(api, ".venv", "bin", "python"), "-I", "-B", "reference/inventory.py", api, "--documentation", tmp)
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	dir := "../platform/httpserver/apidocs/specs"
	files, err := filepath.Glob(filepath.Join(tmp, "*.json"))
	if err != nil || len(files) != 8 {
		t.Fatal(files, err)
	}
	if *updateDocumentation {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, src := range files {
		name := filepath.Join(dir, filepath.Base(src))
		doc, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if *updateDocumentation {
			if err := os.WriteFile(name, doc, 0644); err != nil {
				t.Fatal(err)
			}
		}
		saved, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(saved, doc) {
			t.Errorf("%s is stale: %v", name, err)
		}
	}
}
