package nodes_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestNativeKnowledgeFilters(t *testing.T) {
	var sets []engine.Fields
	if err := json.Unmarshal([]byte(`[{"id":"one","name":"Guide","datasets":[{"id":"ds"}],
 "query":{"mode":"user_query","value":"workflow"},"retrieval":{"mode":"multiple","top_k":3,"weights":{"keyword_setting":{"keyword_weight":1},"unused":true}},
 "metadata_filtering":{"mode":"manual","conditions":{"logical_operator":"or","conditions":[
 {"id":"row","metadata_id":"field","name":"tier","comparison_operator":"=","value":"{{#s.n#}}"},
 {"name":"doc","comparison_operator":"in","value":["doc-{{#s.n#}}","{{#s.n#}}"]},
 {"name":"extra","comparison_operator":"empty","value":"{{#s.unspecified#}}"}
 ]}}}]`), &sets); err != nil {
		t.Fatal(err)
	}
	orig, _ := json.Marshal(sets)
	pool := engine.NewPool()
	if _, err := nodes.NativeKnowledge(sets, pool); err == nil {
		t.Fatal("missing reference accepted")
	}
	if err := pool.Set(engine.Selector{"s", "n"}, 4); err != nil {
		t.Fatal(err)
	}
	for i, r := range []engine.Reader{nil, pool} {
		layer, err := nodes.NativeKnowledge(sets, r)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(layer)
		got := string(data)
		if err != nil || strings.Contains(got, "metadata_id") || strings.Contains(got, "row") || strings.Contains(got, "unused") || !strings.Contains(got, "{{#s.unspecified#}}") {
			t.Fatal(got, err)
		}
		if i == 0 && !strings.Contains(got, `"value":"{{#s.n#}}"`) {
			t.Fatal(got)
		}
		if i == 1 && (!strings.Contains(got, `"value":4`) || !strings.Contains(got, `"value":["doc-4","4"]`)) {
			t.Fatal(got)
		}
	}
	if data, _ := json.Marshal(sets); string(data) != string(orig) {
		t.Fatal("changed the snapshot")
	}
	if _, err := nodes.NativeKnowledge(append(sets, sets[0]), pool); err == nil {
		t.Fatal("duplicate set accepted")
	}
}

func TestNativeKnowledgeLegacyModel(t *testing.T) {
	for _, field := range []string{"metadata_model_config", "model_config"} {
		soul, err := domain.DecodeAgentConfig(`{"knowledge":{"sets":[{"id":"one","name":"Guide","datasets":[{"id":"ds"}],
 "query":{"mode":"generated_query"},"retrieval":{"mode":"multiple","top_k":3},
 "metadata_filtering":{"mode":"automatic","` + field + `":{"provider":"unit","name":"from-legacy","mode":"chat"}}}]}}`)
		if err != nil {
			t.Fatal(err)
		}
		layer, err := nodes.NativeKnowledge(soul.Knowledge.Sets, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(layer)
		if err != nil || !strings.Contains(string(data), `"model_config":{"provider":"unit"`) || !strings.Contains(string(data), "from-legacy") || strings.Contains(string(data), "metadata_model_config") {
			t.Fatal(string(data), err)
		}
	}
}
