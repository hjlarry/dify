package parity

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// Preserve order within each invocation. Separate branches may publish results
// in either order, but the target of an edge must not start before its decision.
func validateOrder(rows []record) error {
	if len(rows) < 2 || rows[0].str("kind") != "GraphRunStarted" {
		return fmt.Errorf("missing run start")
	}
	last := len(rows) - 1
	switch rows[last].str("kind") {
	case "GraphRunSucceeded", "GraphRunPartialSucceeded", "GraphRunFailed", "GraphRunPaused", "GraphRunAborted":
	default:
		return fmt.Errorf("missing terminal event")
	}
	type key struct{ frame, node string }
	starts, finishes := map[key]int{}, map[key]int{}
	active := map[string]bool{}
	for i, row := range rows[1:last] {
		id := key{row.str("frame_id"), row.str("node_id")}
		kind := row.str("kind")
		if strings.HasPrefix(kind, "GraphRun") {
			return fmt.Errorf("unexpected %s in run", kind)
		}
		if kind == "FrameStarted" {
			if active[id.frame] {
				return fmt.Errorf("frame %q already open", id.frame)
			}
			active[id.frame] = true
			continue
		}
		if id.frame != "" && !active[id.frame] {
			return fmt.Errorf("%s outside frame %q", kind, id.frame)
		}
		switch kind {
		case "FrameFinished":
			delete(active, id.frame)
		case "NodeRunStarted":
			if _, ok := starts[id]; ok {
				return fmt.Errorf("%s/%s started twice", id.frame, id.node)
			}
			starts[id] = i
		case "NodeRunSucceeded", "NodeRunException", "NodeRunFailed", "NodeRunPauseRequested":
			if _, ok := starts[id]; !ok {
				return fmt.Errorf("%s/%s finished before start", id.frame, id.node)
			}
			if _, ok := finishes[id]; ok {
				return fmt.Errorf("%s/%s finished twice", id.frame, id.node)
			}
			finishes[id] = i
		}
	}
	for i, row := range rows[1:last] {
		if row.str("kind") != "GraphEdgeTaken" && row.str("kind") != "GraphEdgeSkipped" {
			continue
		}
		frame := row.str("frame_id")
		src, dst := key{frame, row.str("source_node_id")}, key{frame, row.str("target_node_id")}
		if source, ok := starts[src]; ok && source >= i {
			return fmt.Errorf("edge %s before %s", row.str("edge_id"), src.node)
		}
		if target, ok := starts[dst]; ok {
			if target <= i {
				return fmt.Errorf("early join %s at %s", dst.node, row.str("edge_id"))
			}
			if finish, ok := finishes[src]; ok && finish >= target {
				return fmt.Errorf("%s still running at %s", src.node, dst.node)
			}
		}
	}
	return nil
}

func group(rows []record) map[string][]record {
	result := make(map[string][]record)
	for _, r := range rows {
		key := strings.Join([]string{r.str("frame_id"), r.str("node_id"), r.str("edge_id"), r.str("code"), r.str("node")}, "/")
		result[key] = append(result[key], r)
	}
	return result
}

func compareRecords(label string, want, got []record) error {
	if len(want) != len(got) {
		return fmt.Errorf("%s: expected %d records, got %d", label, len(want), len(got))
	}
	for i, r := range want {
		if !reflect.DeepEqual(r, got[i]) {
			return fmt.Errorf("%s[%d] %s attempt %v: expected %v, got %v", label, i, r.str("kind"), r["retry_index"], r, got[i])
		}
	}
	return nil
}

func compareGroups(label string, want, got []record) error {
	if len(want) != len(got) {
		return fmt.Errorf("%s: expected %d records, got %d", label, len(want), len(got))
	}
	actual := group(got)
	for key, rows := range group(want) {
		if err := compareRecords(label+" "+key, rows, actual[key]); err != nil {
			return err
		}
	}
	return nil
}

func compareEvidence(want, got evidence) error {
	if !reflect.DeepEqual(want.Rejection, got.Rejection) {
		return fmt.Errorf("graph rejection: %v vs %v", want.Rejection, got.Rejection)
	}
	if len(got.Phases) != len(want.Phases) {
		return fmt.Errorf("expected %d phases, got %d", len(want.Phases), len(got.Phases))
	}
	for i, expected := range want.Phases {
		actual := got.Phases[i]
		if err := validateOrder(actual.Raw); err != nil {
			return fmt.Errorf("phase %d: %w", i, err)
		}
		if expected.Steps != actual.Steps || expected.Tokens != actual.Tokens {
			return fmt.Errorf("phase %d: steps or token mismatch", i)
		}
		if (expected.Pause == nil) != (actual.Pause == nil) {
			return fmt.Errorf("phase %d: missing or unexpected checkpoint", i)
		}
		if err := compareGroups("engine", expected.Raw, actual.Raw); err != nil {
			return fmt.Errorf("phase %d: %w", i, err)
		}
		if err := compareRecords("visible", expected.Visible, actual.Visible); err != nil {
			return fmt.Errorf("phase %d: %w", i, err)
		}
	}
	if err := compareGroups("child", want.Hidden, got.Hidden); err != nil {
		return err
	}
	return compareGroups("calls", want.Calls, got.Calls)
}

func TestGraphonTraceComparison(t *testing.T) {
	corpus := corpusFor(t)
	for name, c := range corpus {
		if err := compareEvidence(c.Expected, c.Expected); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	mutate := func(name string, edit func(*evidence), matches bool) {
		t.Helper()
		original := corpus[name].Expected
		encoded, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		var changed evidence
		if err = json.Unmarshal(encoded, &changed); err != nil {
			t.Fatal(err)
		}
		edit(&changed)
		if err := compareEvidence(original, changed); (err == nil) != matches {
			t.Errorf("%s: wanted match=%t, got %v", name, matches, err)
		}
	}
	mutate("retry_then_ok", func(e *evidence) { e.Phases[0].Steps++ }, false)
	mutate("issue_170", func(e *evidence) { e.Phases[0].Tokens++ }, false)
	mutate("issue_170", func(e *evidence) { e.Phases[0].Visible[0]["chunk"] = "wrong" }, false)
	mutate("published", func(e *evidence) { raw := e.Phases[0].Raw; raw[len(raw)-1]["outputs"] = nil }, false)
	mutate("parallel_forms", func(e *evidence) { e.Phases = e.Phases[:2] }, false)
	mutate("live_join", func(e *evidence) { e.Phases[0].Raw[1]["kind"] = "GraphRunFailed" }, false)
	mutate("resume", func(e *evidence) { e.Calls = append(e.Calls, e.Calls[0]) }, false)
	mutate("nested_workflow", func(e *evidence) { e.Hidden = e.Hidden[1:] }, false)
	mutate("duplicate_edge", func(e *evidence) { delete(e.Rejection, "message") }, false)
	mutate("diamond", func(e *evidence) {
		rows := e.Phases[0].Raw
		start := func(name string) int {
			return slices.IndexFunc(rows, func(r record) bool { return r.str("kind") == "NodeRunStarted" && r.str("node_id") == name })
		}
		a, b, c := start("left"), start("right"), start("end")
		e.Phases[0].Raw = slices.Concat(rows[:a], rows[b:c], rows[a:b], rows[c:])
		slices.Reverse(e.Calls)
	}, true)
	mutate("diamond", func(e *evidence) {
		rows := e.Phases[0].Raw
		join := slices.IndexFunc(rows, func(r record) bool { return r.str("kind") == "NodeRunStarted" && r.str("node_id") == "end" })
		e.Phases[0].Raw = slices.Concat(rows[:join-2], rows[join:join+1], rows[join-2:join], rows[join+1:])
	}, false)

	saved := *corpus["resume"].Expected.Phases[0].Pause
	saved.Object = "{}"
	if checkPause(&saved, false) == nil {
		t.Fatal("accepted corrupted checkpoint")
	}
	if _, err := loadCorpus(fstest.MapFS{"manifest.json": {Data: []byte(`{"dify":"1.21.0"}`)}}); err == nil {
		t.Fatal("accepted wrong provenance")
	}
}
