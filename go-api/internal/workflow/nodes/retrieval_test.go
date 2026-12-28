package nodes_test

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func retrievalNode(t *testing.T, kind, settings string) engine.Node {
	t.Helper()
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"lookup","data":{"type":"` + kind + `","title":"search",` + settings + `}}],"edges":[{"source":"s","target":"lookup"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("lookup")
	return n
}

func TestLegacyRetrievalInputs(t *testing.T) {
	ctx := t.Context()
	pool := engine.NewPool()
	file := engine.File{Type: "image", TransferMethod: "local_file", Reference: "dify-file-ref:" + base64.RawURLEncoding.EncodeToString([]byte(`{"record_id":"upload"}`))}
	for k, v := range (engine.Fields{"q": "  query  ", "n": 3, "enabled": true, "f": file}) {
		if err := pool.Set(engine.Selector{"s", k}, v); err != nil {
			t.Fatal(err)
		}
	}
	secret, _ := engine.Typed(engine.Secret, "hidden")
	if err := pool.Set(engine.Selector{"s", "secret"}, secret); err != nil {
		t.Fatal(err)
	}
	owner := knowledge.Caller{Tenant: "t", App: "a", Role: "end-user", User: "u"}
	var calls []knowledge.Search
	run := nodes.KnowledgeRetrieval(nodes.RetrievalRuntime{Caller: owner, Legacy: func(ctx context.Context, q knowledge.Search) (knowledge.Result, error) {
		calls = append(calls, q)
		return knowledge.Result{Sources: []knowledge.Object{{"content": "a", "metadata": knowledge.Object{"dataset_id": "kb"}}}, Usage: knowledge.Object{"total_tokens": 7, "total_price": "0.01", "currency": "USD"}}, nil
	}})
	invoke := func(s string) (engine.Result, error) {
		return run(ctx, engine.Invocation{Node: retrievalNode(t, "knowledge-retrieval", s), Variables: pool}, nil)
	}
	const base = `"query_variable_selector":["s","q"],"query_attachment_selector":["s","f"],"dataset_ids":["kb","second"],"retrieval_mode":"multiple",`
	const multiple = `"multiple_retrieval_config":{"top_k":2,"score_threshold":0.3,"reranking_model":{"provider":"cohere","model":"rerank"}}`
	out, err := invoke(base + multiple + `,"metadata_filtering_mode":"manual","metadata_filtering_conditions":{"logical_operator":"or","conditions":[{"name":"level","comparison_operator":">","value":"{{#s.n#}}"},{"name":"active","comparison_operator":"is","value":"{{#s.enabled#}}"},{"name":"doc","comparison_operator":"in","value":["v{{#s.n#}}","{{#s.n#}}"]}] }`)
	if err != nil || len(calls) != 1 {
		t.Fatal(out, err)
	}
	if rendered := out.Outputs["result"].(engine.Value).Markdown(); rendered != "- {'metadata': {'dataset_id': 'kb'}, 'content': 'a'}" {
		t.Fatal(rendered)
	}
	q := calls[0]
	if q.Caller != owner || q.Query != "  query  " || q.TopK != 2 || q.ScoreThreshold != .3 || !q.Rerank || q.Reranker == nil || *q.Reranker != (knowledge.Selection{Provider: "cohere", Model: "rerank"}) || !slices.Equal(q.Attachments, []string{"upload"}) || !slices.Equal(q.Datasets, []string{"kb", "second"}) || q.Filter.Logic != "or" {
		t.Fatal(q)
	}
	for i, want := range []any{int64(3), "True", []string{"v3", "3"}} {
		if !reflect.DeepEqual(q.Filter.Conditions[i].Value, want) {
			t.Fatal(i, q.Filter.Conditions[i])
		}
	}
	if out.Outputs["result"].(engine.Value).Kind() != engine.ArrayObject || out.Usage.Total != 7 || out.Metadata["total_price"] != "0.01" {
		t.Fatal(out)
	}
	out, err = invoke(base + `"multiple_retrieval_config":{"top_k":4,"reranking_mode":"weighted_score","weights":{"vector_setting":{"vector_weight":0.6,"embedding_provider_name":"p","embedding_model_name":"e"},"keyword_setting":{"keyword_weight":0.4}}}`)
	if err != nil || len(calls) != 2 || calls[1].Weights.Vector.Weight != 0.6 || calls[1].Weights.Keyword.Weight != 0.4 || calls[1].Reranker != nil {
		t.Fatal(out, err)
	}
	_, err = invoke(`"dataset_ids":["kb"],"query_variable_selector":["s","q"],"retrieval_mode":"single","single_retrieval_config":{"model":{"name":"classify","provider":"p","completion_params":{"temperature":0}}}`)
	if err != nil || len(calls) != 3 || calls[2].Model.Name != "classify" || calls[2].Model.Parameters["temperature"] == nil {
		t.Fatal(err)
	}
	for _, setting := range []string{
		strings.Replace(base, "\"q\"", "\"secret\"", 1) + multiple,
		strings.Replace(base, "\"f\"", "\"q\"", 1) + multiple,
		base + `"multiple_retrieval_config":{"top_k":1,"reranking_mode":"weighted_score"}`,
		base + multiple + `,"metadata_filtering_mode":"other"`,
	} {
		if _, err := invoke(setting); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Fatal("invalid query accepted", err)
		}
	}
	if out, err = invoke(`"dataset_ids":["kb"],"retrieval_mode":"multiple"`); err != nil || len(out.Outputs) != 0 || len(calls) != 3 {
		t.Fatal(out, err)
	}
	if err := pool.Set(engine.Selector{"s", "q"}, ""); err != nil {
		t.Fatal(err)
	}
	out, err = invoke(`"dataset_ids":["kb"],"query_variable_selector":["s","q"],"retrieval_mode":"single"`)
	if err != nil || len(calls) != 3 || out.Outputs["result"].(engine.Value).Kind() != engine.ArrayObject {
		t.Fatal(out, err)
	}
	_, err = nodes.KnowledgeRetrieval(nodes.RetrievalRuntime{})(ctx, engine.Invocation{Variables: pool, Node: retrievalNode(t, "knowledge-retrieval", base+multiple)}, nil)
	if !errors.Is(err, knowledge.ErrRetrieval) {
		t.Fatal(err)
	}
}
