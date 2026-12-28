package engine_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const graph = `{"nodes":[
  {"type":"custom-note","id":"s","data":{"type":"code"}},
  {"id":"s","data":{"type":"start"}},
  {"id":"other","data":{"type":"trigger-webhook"}},
  {"id":"it","data":{"type":"iteration","start_node_id":"isi"}},
  {"id":"isi","parentId":"it","data":{"type":"iteration-start"}},
  {"id":"loop","data":{"type":"loop","iteration_id":"it","start_node_id":"begin"}},
  {"id":"begin","data":{"type":"loop-start","container_id":"loop","loop_id":"other"}},
  {"id":"job","data":{"type":"code","loop_id":"loop","iteration_id":"it","error_strategy":"fail-branch"}},
  {"id":"put","data":{"type":"assigner","version":"2","items":[{"variable_selector":["conversation","message"]}]}},
  {"id":"a","parentId":"loop","data":{"type":"answer","container_id":"","answer":"{{#conversation.message.key#}}/+{{#conversation.message.key#}}"}},
  {"id":"end","data":{"type":"end","outputs":[{"value_selector":["it","output"],"variable":"first"},{"value_selector":["s","x"],"variable":"second"}]}}
],"edges":[
  {"source":"s","target":"it"},
  {"source":"it","target":"put","id":"edge_0"},
  {"source":"put","target":"a","id":"shared"},
  {"source":"isi","target":"loop","id":"shared"},
  {"source":"begin","target":"job","id":"shared","sourceHandle":"true"},
  {"source":"a","target":"end","id":"last"},
  {"source":"other","target":"it"}
]}`

func TestGraphCompilationAndScopes(t *testing.T) {
	c := workflow.Compiler()
	p, err := c.Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.NodeIDs(), []string{"s", "other", "it", "put", "a", "end"}) || p.RootID() != "s" || len(p.Edges()) != 5 {
		t.Fatal(p.NodeIDs(), p.RootID(), p.Edges())
	}
	if e := p.Incoming("it"); len(e) != 2 || e[0].ID != "edge_1" || e[0].SourceHandle != "source" || e[1].ID != "edge_6" {
		t.Fatal(e)
	}
	it, _ := p.Node("it")
	child, err := it.Child()
	if err != nil || child.RootID() != "isi" || !slices.Equal(child.NodeIDs(), []string{"isi", "loop"}) {
		t.Fatal(child, err)
	}
	loop, _ := child.Node("loop")
	frame, err := loop.Child()
	if err != nil || frame.RootID() != "begin" || frame.Edges()[0].SourceHandle != "true" {
		t.Fatal(frame, err)
	}
	job, _ := frame.Node("job")
	if job.Owner != "loop" || job.Execution != engine.Branch || job.Data()["container_id"] != "loop" {
		t.Fatal(job)
	}
	if !p.BlocksResponse("put", "a") || p.BlocksResponse("put", "end") || !p.BlocksResponse("it", "a") || !p.BlocksResponse("a", "end") || p.BlocksResponse("s", "a") {
		t.Fatal("response gating")
	}
	a, _ := p.Node("a")
	ref := engine.Selector{"conversation", "message", "key"}
	if !reflect.DeepEqual(a.Selectors(), []engine.Selector{ref, ref}) || a.Template()[1].Text != "/+" {
		t.Fatal(a.Template())
	}
	end, _ := p.Node("end")
	if parts := end.Template(); len(parts) != 3 || parts[0].Variable != "first" || parts[1].Text != "\n" || parts[2].Variable != "second" {
		t.Fatal(parts)
	}
	if _, err := c.Compile([]byte(graph), "job"); err == nil || err.Error() != "Root node id job not found in the graph" {
		t.Fatal(err)
	}
	if _, err := c.Compile([]byte(graph), "it"); err == nil || err.Error() != "[INVALID_ROOT] Root node 'it' must declare execution type 'root'." {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, new, want string }{
		{`"source":"s","target":"it"`, `"source":"s","target":"isi"`, "Edge 's->isi' crosses container scopes '' and 'it'"},
		{`"id":"last"`, `"id":"shared"`, "[DUPLICATE_EDGE_ID] Duplicate graph edge ID: shared in scope ''"},
		{`"id":"last"`, `"id":null`, "Graph edge ID must be a non-empty string"},
		{`"sourceHandle":"true"`, `"sourceHandle":null`, "[INVALID_EDGE] Graph edge at index 4: sourceHandle must be a string."},
		{`"id":"job"`, `"id":"s"`, "[DUPLICATE_NODE_ID] Duplicate graph node ID: s"},
		{`"parentId":"it"`, `"parentId":"missing"`, "Nodes reference unknown or cyclic containers: ['isi']"},
		{`"parentId":"it"`, `"parentId":"s"`, "Edge 'isi->loop' crosses container scopes 's' and 'it'"},
		{`"type":"iteration"`, `"type":"code"`, "Node 'it' owns child nodes but is not a container"},
		{`"type":"loop","iteration_id":"it"`, `"type":"loop"`, "Node 'job' has ambiguous legacy container owners; set data.container_id"},
		{`"source":"begin","target":"job"`, `"source":"job","target":"job"`, "[CYCLE] Graph scope 'loop' contains a cycle: job -> job"},
		{`"source":"a","target":"end"`, `"source":"a","target":"it"`, "[CYCLE] Graph scope '' contains a cycle: it -> put -> a -> it"},
	} {
		raw := strings.Replace(graph, tc.old, tc.new, 1)
		if _, err := c.Compile([]byte(raw), ""); err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v, want %s", tc.old, err, tc.want)
		}
	}
	_, err = c.Compile([]byte(strings.Replace(graph, `"source":"s","target":"it"`, `"source":"z","target":"absent"`, 1)), "")
	var ve *engine.ValidationError
	if !errors.As(err, &ve) || len(ve.Issues) != 2 || ve.Issues[0].Code != "MISSING_NODE" || ve.Issues[1].NodeID != "absent" {
		t.Fatal(err)
	}
}

func TestPlanReuseIsolation(t *testing.T) {
	cache := engine.NewCache(workflow.Compiler(), 8)
	key := engine.PlanKey{Tenant: "t", App: "a", Workflow: "w", Revision: "1"}
	var wg sync.WaitGroup
	plans := make([]*engine.Plan, 48)
	for i := range plans {
		wg.Go(func() {
			p, err := cache.Compile(key, []byte(graph))
			if err != nil {
				t.Error(err)
				return
			}
			plans[i] = p
			p.NodeIDs()[0] = "changed"
			p.Edges()[0].ID = "changed"
			p.Outgoing("s")[0].Target = "changed"
			p.Incoming("it")[0].Source = "changed"
			p.Responses()[0] = "changed"
			a, _ := p.Node("a")
			a.Template()[0].Selector[0] = "changed"
			a.Selectors()[0][1] = "changed"
			put, _ := p.Node("put")
			put.Data()["items"].([]any)[0].(map[string]any)["variable_selector"].([]any)[0] = "changed"
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	p := plans[0]
	for _, plan := range plans {
		if plan != p {
			t.Fatal("split cold miss")
		}
	}
	a, _ := p.Node("a")
	put, _ := p.Node("put")
	if p.NodeIDs()[0] != "s" || p.Edges()[0].ID != "edge_1" || p.Outgoing("s")[0].Target != "it" || p.Incoming("it")[0].Source != "s" || p.Responses()[0] != "a" ||
		a.Template()[0].Selector[0] != "conversation" || a.Selectors()[0][1] != "message" || put.Data()["items"].([]any)[0].(map[string]any)["variable_selector"].([]any)[0] != "conversation" {
		t.Fatal("modified shared plan")
	}
	for _, mutate := range []func(*engine.PlanKey){
		func(k *engine.PlanKey) { k.Tenant = "t2" }, func(k *engine.PlanKey) { k.App = "a2" }, func(k *engine.PlanKey) { k.Workflow = "w2" }, func(k *engine.PlanKey) { k.Revision = "2" }, func(k *engine.PlanKey) { k.Entry = "other" },
	} {
		k := key
		mutate(&k)
		other, err := cache.Compile(k, []byte(graph))
		if err != nil || other == p || k.Entry != "" && other.RootID() != k.Entry {
			t.Fatal(k, other, err)
		}
	}
	changed, err := cache.Compile(key, []byte(strings.Replace(graph, "/+", "edit", 1)))
	if err != nil || changed == p {
		t.Fatal("changed revision reused", err)
	}
	key.Revision = "draft"
	p1, e1 := cache.Compile(key, []byte(graph))
	p2, e2 := cache.Compile(key, []byte(graph))
	if e1 != nil || e2 != nil || p1 == p2 {
		t.Fatal("draft cached", e1, e2)
	}
}
