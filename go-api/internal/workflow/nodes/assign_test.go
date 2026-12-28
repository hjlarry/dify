package nodes_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestVariableAssignmentTransaction(t *testing.T) {
	const prefix = `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"assigner","version":"2","items":[
 {"variable_selector":["conversation","n"],"operation":"+=","input_type":"constant","value":1},
 {"variable_selector":["conversation","n"],"operation":"*=","input_type":"constant","value":3},
 {"variable_selector":["conversation","values"],"operation":"append","input_type":"variable","value":["conversation","n"]},
 {"variable_selector":["conversation","n"],"operation":"/=","input_type":"constant","value":2},
 {"variable_selector":["conversation","values"],"operation":"extend","input_type":"variable","value":["s","items"]},
 {"variable_selector":["conversation","values"],"operation":"remove-first","input_type":"variable"},
 {"variable_selector":["conversation","values"],"operation":"remove-last","input_type":"variable"},
 {"variable_selector":["conversation","object"],"operation":"set","input_type":"constant","value":"{\"x\":1}"},
 {"variable_selector":["conversation","v"],"operation":"over-write","input_type":"variable","value":["s","empty"]}`
	for _, extra := range []string{"", `,{"variable_selector":["conversation","n"],"operation":"/=","input_type":"constant","value":0}`, `,{"variable_selector":["conversation","n"],"operation":"append","input_type":"variable","value":["s","empty"]}`} {
		p, err := workflow.Compiler().Compile([]byte(prefix+extra+`]}}],"edges":[{"source":"s","target":"a"}]}`), "")
		if err != nil {
			t.Fatal(err)
		}
		pool := engine.NewPool()
		for k, v := range (engine.Fields{"n": 2, "values": []int{0}, "object": engine.Fields{}, "v": "unchanged"}) {
			if err := pool.Set(engine.Selector{"conversation", k}, v); err != nil {
				t.Fatal(err)
			}
		}
		for k, v := range (engine.Fields{"items": []int{10, 20}, "empty": nil}) {
			if err := pool.Set(engine.Selector{"s", k}, v); err != nil {
				t.Fatal(err)
			}
		}
		before := pool.ByPrefix("conversation")
		initial, _ := pool.Variable(engine.Selector{"conversation", "n"})
		writes := 0
		e := engine.Engine{Registry: engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "assigner", Version: "2"}: nodes.AssignV2}}
		_, err = e.Run(t.Context(), p, pool, func(_ context.Context, e engine.Event) error {
			if e.Kind == engine.NodeRunVariableUpdated {
				writes++
				if e.NodeVersion != "1" || e.ExecutorVersion != "2" {
					t.Error(e.NodeVersion, e.ExecutorVersion)
				}
			}
			return nil
		})
		after := pool.ByPrefix("conversation")
		if extra != "" {
			if err == nil || writes != 0 || !reflect.DeepEqual(before, after) {
				t.Fatal("partial commit", after, err)
			}
			continue
		}
		current, _ := pool.Variable(engine.Selector{"conversation", "n"})
		if err != nil || initial.ID != current.ID || current.Value.Kind() != engine.Float || writes != 3 || after["n"] != 4.5 || after["v"] != "unchanged" || !reflect.DeepEqual(after["values"], []any{int64(9), int64(10)}) || after["object"].(engine.Fields)["x"] != int64(1) {
			t.Fatal(after, writes, err)
		}
	}
}
