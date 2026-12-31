package contract_test

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var refreshFrom = flag.String("refresh-from", "", "re-export a reviewed clean KnowledgeFS checkout")

func save(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func saveJSON(t *testing.T, name string, data any) {
	t.Helper()
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	save(t, name, append(b, '\n'))
}

// Keep the normal check offline. Export to a temporary directory and verify
// the source revision again before comparing with the Go product registry.
func exportPin(t *testing.T, root string) artifacts {
	if !filepath.IsAbs(root) {
		t.Fatal("-refresh-from requires an absolute path")
	}
	run := func(program string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), program, args...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s %s: %v", program, args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	cleanCommit := func() string {
		if run("git", "status", "--porcelain") != "" {
			t.Fatal("KnowledgeFS checkout must be clean")
		}
		return run("git", "rev-parse", "HEAD")
	}
	rev := cleanCommit()
	p := provenance{1, "https://github.com/langgenius/knowledge-fs", rev, run("git", "rev-parse", rev+"^{tree}")}
	dir := t.TempDir()
	run("pnpm", "openapi:export", "--", "--output", filepath.Join(dir, openapi))
	run("pnpm", "capability:export", "--", "--output", filepath.Join(dir, operations))
	up := artifacts(filepath.Join(root, "contracts"))
	for _, name := range []string{profile, vector} {
		save(t, filepath.Join(dir, name), up.read(t, name))
	}
	if cleanCommit() != rev {
		t.Fatal("KnowledgeFS revision changed during export")
	}
	saveJSON(t, filepath.Join(dir, source), p)
	return artifacts(dir)
}
