package acceptance_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// Keep the review table tied to actual declarations. This catches stale
// links as packages change. Behavioral assertions live in the named tests.
func checkWorkerSymbol(t *testing.T, ref string, test bool) {
	t.Helper()
	file, name, _ := strings.Cut(ref, "#")
	if name == "" || !filepath.IsLocal(file) || (!strings.HasPrefix(file, "internal/") && !strings.HasPrefix(file, "cmd/")) ||
		!strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") != test ||
		test && !strings.HasPrefix(name, "Test") {
		t.Fatalf("invalid worker reference %q", ref)
	}
	src, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../..", file), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range src.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == name && fn.Body != nil && len(fn.Body.List) > 0 && (!test || fn.Recv == nil && fn.Type.Params.NumFields() == 1) {
			return
		}
	}
	t.Fatalf("missing worker reference %q", ref)
}

func TestWorkerReconciliation(t *testing.T) {
	pending := map[string]bool{}
	for _, job := range inventory(t, "tasks") {
		pending[job[0]] = true
	}
	removed := map[string]bool{}
	for _, policy := range exclusions(t) {
		removed[policy.ID] = true
	}
	covered := map[string]string{}
	counts := map[string]int{}
	for _, row := range inventory(t, "workers") {
		name, kind, owner, proof := row[0], row[1], row[2], row[3]
		if !pending[name] {
			t.Fatalf("duplicate or unknown task %s", name)
		}
		delete(pending, name)
		switch kind {
		case "excluded":
			if !removed[owner] || proof != "-" {
				t.Fatalf("missing scope decision %v", row)
			}
		case "worker", "inline", "in-process", "external", "drain":
			checkWorkerSymbol(t, owner, false)
			checkWorkerSymbol(t, proof, true)
		default:
			t.Fatalf("unknown disposition %v", row)
		}
		covered[name] = kind
		counts[kind]++
	}
	if len(pending) != 0 {
		t.Fatal("unresolved tasks", pending)
	}
	schedules := map[string]int{}
	for _, s := range inventory(t, "schedules") {
		kind := covered[s[1]]
		if kind != "worker" && kind != "external" && kind != "excluded" {
			t.Fatalf("schedule without an owner %v", s)
		}
		schedules[kind]++
	}
	t.Log("tasks", counts, "schedules", schedules)
}
