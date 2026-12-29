package parity

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// The positional v1 filter in the old recording emits the already-accepted
// prefix again. Prove its exact extent before comparing the new deliveries.
func visiblePhase(t *testing.T, s scenario, n int) []record {
	t.Helper()
	rows := s.Expected.Phases[n].Visible
	if s.Case.Name != "legacy_resume" || n == 0 {
		return rows
	}
	before := s.Expected.Phases[n-1].Visible
	if len(before) == 0 || len(rows) < len(before) || compareRecords("legacy-prefix", before, rows[:len(before)]) != nil {
		t.Fatal("legacy replay prefix changed")
	}
	return rows[len(before):]
}

func TestGraphonDifferentialReplay(t *testing.T) {
	corpus := corpusFor(t)
	var rejected, paused, regular, aborted int
	for _, name := range slices.Sorted(maps.Keys(corpus)) {
		scene := corpus[name]
		t.Run(name, func(t *testing.T) {
			switch {
			case scene.Case.Invalid:
				rejected++
				checkCompilation(t, scene)
			case scene.Case.Family == "pause":
				paused++
				checkPhases(t, scene)
			case abortBoundary[name] != "":
				aborted++
				checkAbort(t, scene, abortBoundary[name])
			default:
				regular++
				if len(scene.Expected.Phases) != 1 {
					t.Fatal("unhandled phase count")
				}
				checkExecution(t, scene)
			}
		})
	}
	if rejected != 6 || paused != 4 || aborted != 4 || regular != 45 {
		t.Fatal("unexpected coverage", rejected, paused, aborted, regular)
	}
}

func TestGraphonDivergenceLocation(t *testing.T) {
	rows := corpusFor(t)["retry_then_ok"].Expected.Phases[0].Raw
	changed := slices.Clone(rows)
	index := slices.IndexFunc(rows, func(v record) bool { return v.str("node_id") == "service" && v.str("kind") == "NodeRunSucceeded" })
	if index < 0 {
		t.Fatal("missing retry")
	}
	changed[index] = maps.Clone(rows[index])
	changed[index]["outputs"] = nil
	err := compareGroups("engine", rows, changed)
	if err == nil || !strings.Contains(err.Error(), "frame=root node=service attempt=2 NodeRunSucceeded.outputs") {
		t.Fatal(err)
	}
	if err := compareGroups("engine", rows, rows[:len(rows)-1]); err == nil || !strings.Contains(err.Error(), "missing GraphRun") {
		t.Fatal(err)
	}
	if err := compareGroups("engine", rows, append(slices.Clone(rows), rows[index])); err == nil || !strings.Contains(err.Error(), "unexpected NodeRunSucceeded") {
		t.Fatal(err)
	}
}
