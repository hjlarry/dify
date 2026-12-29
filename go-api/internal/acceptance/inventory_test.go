package acceptance_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The files are captures of the pinned reference, including intentionally
// removed features. No Flask or Celery installation is needed by the Go suite.
func inventory(t *testing.T, name string) [][4]string {
	t.Helper()
	data, err := os.ReadFile("testdata/surface/" + name + ".tsv")
	if err != nil {
		t.Fatal(err)
	}
	var rows [][4]string
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			t.Fatalf("%s line %d: malformed row", name, i+1)
		}
		for _, field := range fields {
			if field == "" {
				t.Fatalf("%s line %d: missing field", name, i+1)
			}
		}
		rows = append(rows, [4]string(fields))
	}
	return rows
}

func TestReferenceInventory(t *testing.T) {
	routes := map[string]bool{}
	for _, r := range inventory(t, "routes") {
		key := r[0] + " " + r[1]
		if routes[key] || !strings.HasPrefix(r[1], "/") {
			t.Fatalf("ambiguous route %s", key)
		}
		routes[key] = true
	}
	jobs := map[string]bool{}
	for _, job := range inventory(t, "tasks") {
		if jobs[job[0]] {
			t.Fatalf("duplicate task %s", job[0])
		}
		jobs[job[0]] = true
	}
	schedules := map[string]bool{}
	for _, s := range inventory(t, "schedules") {
		if schedules[s[0]] || !jobs[s[1]] || !json.Valid([]byte(s[3])) {
			t.Fatalf("invalid schedule %v", s)
		}
		schedules[s[0]] = true
	}
	if len(routes) != 1754 || len(jobs) != 141 || len(schedules) != 55 {
		t.Fatalf("1.21.1 inventory changed: %d routes, %d tasks, %d schedules", len(routes), len(jobs), len(schedules))
	}
}
