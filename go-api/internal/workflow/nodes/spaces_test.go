package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func spaceResult(id, mode string, texts ...string) knowledge.SpaceResult {
	r := knowledge.SpaceResult{Trace: "trace-" + id, Mode: mode}
	r.Metrics.Flags = []string{"degraded"}
	for i, text := range texts {
		r.Items = append(r.Items, knowledge.SpaceItem{Node: id + string(rune('0'+i)), Text: text, Projections: []string{"p"}, Score: .2 + float64(i)*.1, Sources: []string{"dense"}, Citation: engine.Fields{"document_asset_id": "asset-" + id, "artifact_hash": "hash", "document_title": "Guide", "document_version": 2, "section_path": []any{" First ", "第二节"}, "logical_document_id": "doc", "logical_document_revision": 3, "page_number": 0}})
	}
	return r
}

func TestBalancedSpaceRerank(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	n := retrievalNode(t, "knowledge-retrieval-v2", `"query_variable_selector":["s","q"],"control_space_ids":[" alpha ","beta","alpha"],"metadata_filters":{"node_kinds":["section"],"tags":["help"]},"metadata_filtering_mode":"manual","metadata_filtering_conditions":{"conditions":[{"id":"field","metadata_type":"number","name":"level","comparison_operator":"≥","value":"{{#s.n#}}"}]},"top_n":2,"score_threshold":0.4,"reranking_model":{"provider":"demo","model":"rank"}`)
	p := engine.NewPool()
	if p.Set(engine.Selector{"s", "q"}, "  search  ") != nil || p.Set(engine.Selector{"s", "n"}, 4) != nil {
		t.Fatal("fixture")
	}
	caller := knowledge.Caller{Tenant: "t", App: "app", User: "account", Role: "account"}
	finishBeta := make(chan string, 1)
	var calls atomic.Int32
	rt := nodes.RetrievalRuntime{Caller: caller, Space: func(ctx context.Context, q knowledge.SpaceQuery) (knowledge.SpaceResult, error) {
		calls.Add(1)
		if q.Caller != caller || q.Query != "search" || q.QueryID == "" || q.Filters["nodeKinds"] == nil || q.Filters["tags"] == nil {
			t.Error("missing scope or filters")
		}
		custom := q.Filters["customMetadata"].(engine.Fields)
		cond := custom["conditions"].([]any)[0].(engine.Fields)
		if custom["logicalOperator"] != "and" || cond["value"] != int64(4) || cond["fieldType"] != "number" {
			t.Error(custom)
		}
		if q.ControlSpace == "beta" {
			finishBeta <- q.QueryID
			return spaceResult("beta", "fast", "beta", "later"), nil
		}
		select {
		case x := <-finishBeta:
			if x != q.QueryID {
				t.Error("query id changed")
			}
		case <-ctx.Done():
			return knowledge.SpaceResult{}, ctx.Err()
		}
		return spaceResult("alpha", "deep", "中文🙂", ""), nil
	}, Rerank: func(_ context.Context, q knowledge.RerankRequest) (knowledge.Ranking, error) {
		if q.Caller != caller || q.Model.Provider != "demo" || q.Model.Model != "rank" || q.TopN != 2 || *q.Threshold != .4 || !slices.Equal(q.Documents, []string{"中文🙂", "beta", "First / 第二节", "later"}) {
			t.Fatal(q)
		}
		return knowledge.Ranking{Model: *q.Model, Docs: []knowledge.Score{{Index: 1, Score: .7}, {Index: 0, Score: .7}, {Index: 3, Score: .1}}}, nil
	}}
	result, err := nodes.KnowledgeSpaces(rt)(ctx, engine.Invocation{Node: n, Variables: p}, nil)
	if err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	metrics := result.Outputs["metrics"].(engine.Fields)
	items := result.Outputs["result"].(engine.Value).Raw().([]any)
	if len(items) != 2 || metrics["mode"] != "mixed" || !slices.Equal(metrics["degradation_flags"].([]string), []string{"degraded"}) {
		t.Fatal(result)
	}
	if rendered := result.Outputs["result"].(engine.Value).Markdown(); !strings.HasPrefix(rendered, "- {'content': ") || !strings.Contains(rendered, "'metadata': {'citation': {'artifact_hash': ") {
		t.Fatal(rendered)
	}
	first := items[0].(engine.Fields)["metadata"].(engine.Fields)
	if first["dataset_id"] != "alpha" || first["document_id"] != "doc" || first["score"] != .7 || first["space_score"] != .2 || first["segment_word_count"] != int64(3) || first["citation"].(engine.Fields)["page_number"] != int64(0) || items[1].(engine.Fields)["content"] != "beta" {
		t.Fatal(items)
	}
	for _, scores := range [][]knowledge.Score{{{Index: 1}, {Index: 1}}, {{Index: 6}}, {{Index: 0, Score: math.NaN()}}} {
		rt.Rerank = func(context.Context, knowledge.RerankRequest) (knowledge.Ranking, error) {
			return knowledge.Ranking{Docs: scores}, nil
		}
		_, err := nodes.KnowledgeSpaces(rt)(ctx, engine.Invocation{Node: n, Variables: p}, nil)
		var failure *engine.NodeError
		if !errors.As(err, &failure) || failure.Type != "KnowledgeFSRetrievalContractError" {
			t.Fatal(err)
		}
	}
}

func TestImageAndAutomaticSpaceFilters(t *testing.T) {
	p := engine.NewPool()
	img := engine.File{Type: "image", TransferMethod: "local_file", Reference: "id", Filename: "uploaded.png"}
	if p.Set(engine.Selector{"s", "image"}, img) != nil {
		t.Fatal("fixture")
	}
	invoke := func(rt nodes.RetrievalRuntime) (engine.Result, error) {
		n := retrievalNode(t, "knowledge-retrieval-v2", `"control_space_ids":["a"],"query_variable_selector":["s","q"],"query_attachment_selector":["s","image"],"metadata_filtering_mode":"automatic"`)
		return nodes.KnowledgeSpaces(rt)(t.Context(), engine.Invocation{Node: n, Variables: p}, nil)
	}
	var requests, misses int
	rt := nodes.RetrievalRuntime{Caller: knowledge.Caller{Tenant: "t", App: "a", Role: "end-user", User: "u"},
		Image: func(ctx context.Context, o knowledge.Caller, f engine.File) (knowledge.QueryImage, error) {
			if o.User != "u" || f != img {
				t.Fatal("unauthorized image")
			}
			return knowledge.QueryImage{Size: 200, Media: "image/png", Grant: "private-grant", Upload: "id"}, nil
		},
		Space: func(_ context.Context, q knowledge.SpaceQuery) (knowledge.SpaceResult, error) {
			requests++
			if len(q.Images) != 1 || q.Images[0].Grant != "private-grant" {
				return knowledge.SpaceResult{}, errors.New("missing grant")
			}
			if q.Query == "" {
				return spaceResult("a", "deep", "first", "second"), nil
			}
			if q.Filters["customMetadata"].(engine.Fields)["logicalOperator"] != "or" {
				t.Error("automatic metadata missing")
			}
			return spaceResult("a", "deep"), nil
		},
		Capture: func(_ context.Context, q knowledge.SpaceQuery, r knowledge.SpaceResult) {
			misses++
			if len(q.Images) != 0 || r.Trace != "trace-a" {
				t.Fatal("unsafe capture")
			}
		},
	}
	result, err := invoke(rt)
	if err != nil || result.Outputs["result"].(engine.Value).Raw().([]any)[0].(engine.Fields)["content"] != "second" {
		t.Fatal(result, err)
	}
	b, _ := json.Marshal(result)
	if strings.Contains(string(b), "private-grant") || !strings.Contains(string(b), "uploaded.png") {
		t.Fatal("unsafe logs")
	}
	if err := p.Set(engine.Selector{"s", "image"}, []any{img, img}); err != nil {
		t.Fatal(err)
	}
	if _, err = invoke(rt); err == nil || requests != 1 {
		t.Fatal("duplicate image admitted")
	}
	if p.Set(engine.Selector{"s", "image"}, img) != nil || p.Set(engine.Selector{"s", "q"}, "question") != nil {
		t.Fatal("fixture")
	}
	rt.Automatic = func(context.Context, knowledge.AutomaticFilterRequest) (knowledge.AutomaticFilter, error) {
		return knowledge.AutomaticFilter{}, errors.New("moderation")
	}
	if _, err = invoke(rt); err == nil || requests != 1 {
		t.Fatal("unfiltered retry")
	}
	rt.Automatic = func(context.Context, knowledge.AutomaticFilterRequest) (knowledge.AutomaticFilter, error) {
		return knowledge.AutomaticFilter{Usage: engine.Fields{"total_tokens": 8}, Metrics: engine.Fields{"applied": true}, Conditions: []knowledge.Condition{{Name: "author", FieldType: "string", Operator: "is", Value: "u"}}}, nil
	}
	result, err = invoke(rt)
	if err != nil || misses != 1 || requests != 2 || result.Usage.Total != 8 {
		t.Fatal(result, err, misses, requests)
	}
}
