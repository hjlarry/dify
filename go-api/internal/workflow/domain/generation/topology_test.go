package generation

import (
	"strings"
	"testing"
)

func TestBuilderTopology(t *testing.T) {
	reply, e := DecodeReply("Planner", `{"nodes":[{"node_type":"start","id":"s"},{"id":"m","node_type":"llm"},{"id":"c","node_type":"code"},{"id":"t","node_type":"template-transform","action":"keep"},{"id":"j","node_type":"variable-aggregator"}],"edges":[{"source":"s","target":"m"},{"source":"s","target":"c"},{"source":"m","target":"t"}],"start_inputs":[{"variable":"query","label":"<实际>"},{"variable":" "}],"node_outputs":{"c":["value"],"m":["status"],"t":["fake"]},"node_output_contracts":{"m":{"status":{"meaning":" success ","representation":" boolean "},"ghost":{"meaning":"skip","representation":"skip"}},"t":{"fake":{"meaning":"skip","representation":"skip"}}}}`)
	if e != nil {
		t.Fatal(e)
	}
	p, e := reply.Plan("auto")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{`"nodes":[{"node_type":"start","id":"s"}`, `"start_inputs":[{"variable":"query","label":"<实际>"}]`, `"native_variable_aggregator_contract":{"node_ids":["j"]`} {
		if !strings.Contains(p.Topology, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(p.Topology, "node_outputs") {
		t.Fatal("published unvalidated output hints")
	}
	if s := p.outputSection("m"); !strings.Contains(s, "spelled exactly: 'status'") || !strings.Contains(s, "- c: 'value'") {
		t.Fatal(s)
	}
	if s := p.outputSection("t"); !strings.Contains(s, "'structured_output.status'") || strings.Contains(s, "fake") {
		t.Fatal(s)
	}
	if s := p.contractSection(); !strings.Contains(s, `- m.structured_output.status: {"meaning":"success","representation":"boolean"}`) || strings.Contains(s, "skip") {
		t.Fatal(s)
	}
}

func TestUpstreamContext(t *testing.T) {
	p := Plan{Nodes: []Object{{"id": "http", "node_type": "http-request"}, {"id": "t", "node_type": "template-transform", "action": "keep"}, {"id": "s", "node_type": "start"}, {"id": "e", "node_type": "end"}},
		Edges: []Object{{"source": "s", "target": "http"}, {"source": "s", "target": "t"}, {"source": "http", "target": "e"}, {"source": "e", "target": "http"}}}
	current := map[string]Object{"t": {"data": Object{"type": "template-transform", "version": "1", "template": "private"}}}
	snapshot := snapshotProducers(p, current, 1)
	system, user := snapshot.sections("e")
	if !strings.Contains(user, `"producer_ids":["http"]`) || strings.Contains(user, "retained-config") || system != constantRules+"\n\n"+httpRules {
		t.Fatal(user)
	}
	system, user = snapshot.sections("t")
	if system != constantRules || !strings.Contains(user, "retained-config") || strings.Contains(user, "private") || strings.Contains(user, "producer_ids") {
		t.Fatal(user)
	}
	_, user = snapshotProducers(p, current, 2).sections("s")
	if strings.Count(user, "unavailable") != 2 {
		t.Fatal(user)
	}
}
