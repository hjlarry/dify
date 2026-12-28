package parity

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestGraphonVariableTypes(t *testing.T) {
	writes, pauses := 0, 0
	for name, ref := range corpusFor(t) {
		for _, phase := range ref.Expected.Phases {
			for _, ev := range phase.Raw {
				if ev.str("kind") != "FrameVariablesUpdated" {
					continue
				}
				raw, err := json.Marshal(ev["writes"])
				var updates []struct {
					Selector engine.Selector
					Type     engine.Kind
					Value    json.RawMessage
				}
				if err != nil || json.Unmarshal(raw, &updates) != nil {
					t.Fatal(name, "bad write")
				}
				p := engine.NewPool()
				for _, item := range updates {
					v, err := engine.DecodeValue(item.Type, item.Value)
					if err != nil || v.Kind() != item.Type {
						t.Fatalf("%s %s %s: %v", name, item.Selector, item.Type, err)
					}
					if err := p.Set(item.Selector, v); err != nil {
						t.Fatal(name, err)
					}
					writes++
				}
				saved, err := p.Snapshot()
				if err != nil {
					t.Fatal(name, err)
				}
				next, err := engine.RestorePool(saved)
				if err != nil || !reflect.DeepEqual(next.Entries(), p.Entries()) {
					t.Fatal(name, "typed write snapshot", err)
				}
			}
			if phase.Pause != nil {
				var context struct {
					Runtime string `json:"serialized_graph_runtime_state"`
				}
				var state struct {
					Pool json.RawMessage `json:"variable_pool"`
				}
				if json.Unmarshal([]byte(phase.Pause.Object), &context) != nil || json.Unmarshal([]byte(context.Runtime), &state) != nil {
					t.Fatal(name, "pause serialization")
				}
				p, err := engine.RestorePool(state.Pool)
				if err != nil {
					t.Fatal(name, err)
				}
				saved, err := p.Snapshot()
				if err != nil {
					t.Fatal(name, err)
				}
				type snapshot struct {
					Nodes []string       `json:"node_ids"`
					Vars  map[string]any `json:"variable_dictionary"`
				}
				var a, b snapshot
				if json.Unmarshal(state.Pool, &a) != nil || json.Unmarshal(saved, &b) != nil {
					t.Fatal("snapshot")
				}
				slices.Sort(a.Nodes)
				if !reflect.DeepEqual(a, b) {
					t.Fatal(name, "changed pause variable data")
				}
				pauses++
			}
		}
	}
	if writes < 500 || pauses < 5 {
		t.Fatal("incomplete corpus", writes, pauses)
	}
	t.Logf("%d typed writes and %d paused pools", writes, pauses)
}
