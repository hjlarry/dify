package nodes_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestListFilterAndExtraction(t *testing.T) {
	first := engine.File{Type: "document", TransferMethod: "local_file", Reference: "one", Filename: "a.txt", Size: 50}
	second := engine.File{Type: "image", TransferMethod: "local_file", Reference: "two", Filename: "b.png", Size: 40}
	third := engine.File{Type: "document", TransferMethod: "local_file", Reference: "three", Filename: "c.txt", Size: 30}
	for _, tc := range []struct {
		name, settings   string
		values, expected []any
		fails            bool
	}{
		{"number", `"filter_by":{"enabled":true,"conditions":[{"comparison_operator":"≥","value":"{{#s.min#}}"}]},"extract_by":{"enabled":true,"serial":"2"}`, []any{1, 4, 9, 3}, []any{9}, false},
		{"precise", `"order_by":{"enabled":true,"value":"asc"}`, []any{int64(9007199254740993), int64(9007199254740992)}, []any{int64(9007199254740992), int64(9007199254740993)}, false},
		{"fraction", `"filter_by":{"enabled":true,"conditions":[{"comparison_operator":"≠","value":"1.5"}]}`, []any{1, 1.5, 3}, []any{1, 3}, false},
		{"bool", `"filter_by":{"enabled":true,"conditions":[{"comparison_operator":"is not","value":false}]}`, []any{false, true, false, true}, []any{true, true}, false},
		{"string", `"filter_by":{"enabled":true,"conditions":[{"comparison_operator":"not empty"},{"comparison_operator":"start with","value":"a"}]},"limit":{"enabled":true,"size":1},"order_by":{"enabled":true,"value":"desc"}`, []any{"a", "", "ab", "c"}, []any{"ab"}, false},
		{"files", `"filter_by":{"enabled":true,"conditions":[{"key":"type","comparison_operator":"in","value":["document"]}]},"order_by":{"enabled":true,"key":"size"}`, []any{first, second, third}, []any{third, first}, false},
		{"zero", `"limit":{"enabled":true,"size":0}`, []any{first, second}, []any{}, false},
		{"invalid", `"extract_by":{"enabled":true,"serial":"0"}`, []any{"one"}, nil, true},
		{"empty", `"extract_by":{"enabled":true,"serial":"1"}`, []any{}, []any{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"sort","data":{"type":"list-operator","variable":["s","items"],`+tc.settings+`}}],"edges":[{"source":"s","target":"sort"}]}`), "")
			if err != nil {
				t.Fatal(err)
			}
			v, _ := engine.NewValue(tc.values)
			pool, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{Inputs: engine.Fields{"items": tc.values, "min": 3}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := (engine.Engine{Registry: engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "list-operator", Version: "1"}: nodes.ListOperator}}).Run(t.Context(), p, pool, nil)
			if tc.fails {
				if err == nil {
					t.Fatal("expected failure")
				}
				return
			}
			if err != nil {
				t.Fatal(out, err)
			}
			original, _ := pool.Get(engine.Selector{"s", "items"})
			got, _ := pool.Get(engine.Selector{"sort", "result"})
			want, _ := engine.NewValue(tc.expected)
			if got.Kind() != v.Kind() || !reflect.DeepEqual(original.Raw(), v.Raw()) || !reflect.DeepEqual(want.Raw(), got.Raw()) {
				t.Fatal(got.Kind(), got.Raw(), v.Kind(), original)
			}
			if len(tc.expected) == 0 {
				for _, k := range []string{"first_record", "last_record"} {
					if _, err := pool.Require(engine.Selector{"sort", k}, engine.Null); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestGroupedAggregate(t *testing.T) {
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"g","data":{"type":"variable-assigner","advanced_settings":{"group_enabled":true,"groups":[{"group_name":"null","variables":[["s","missing"],["s","explicit"],["s","fallback"]]},{"group_name":"empty","variables":[["s","empty"],["s","fallback"]]},{"group_name":"field","variables":[["s","obj","key"]]},{"group_name":"none","variables":[["s","missing"]]}]}}}],"edges":[{"source":"s","target":"g"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{Inputs: engine.Fields{"explicit": nil, "empty": "", "fallback": "ignored", "obj": engine.Fields{"key": false}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (engine.Engine{Registry: engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "variable-aggregator", Version: "1"}: nodes.Aggregate}}).Run(t.Context(), p, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(pool.ByPrefix("g"))
	if err != nil || string(b) != `{"empty":{"output":""},"field":{"output":false},"null":{"output":null}}` {
		t.Fatal(string(b), err)
	}
}
