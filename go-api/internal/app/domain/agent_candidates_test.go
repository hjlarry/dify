package domain

import "testing"

func TestComposerCandidateLimits(t *testing.T) {
	c, err := StoredComposer(`{"knowledge":{"sets":[{"name":"kb","id":"s","query":{"mode":"generated_query"},"retrieval":{"mode":"multiple"},
 "datasets":[{"id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","name":"cached","description":"retained"}]}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	src := ComposerCandidates{Composer: c}
	labels := map[string]View{"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a": {"name": "current", "description": ""}}
	items := make([]map[string]any, 201)
	for i := range items {
		items[i] = map[string]any{"id": i}
	}
	for _, n := range []int{199, 200, 201} {
		v := src.Response(labels, items[:n])
		s := v["allowed_soul_candidates"].(View)
		tools := s["dify_tools"].([]View)
		if v["truncated"] != (n > 200) || len(tools) != min(n, 200) || tools[len(tools)-1]["id"] != len(tools)-1 {
			t.Fatal(n, v)
		}
		selected := s["knowledge_sets"].([]View)[0]
		ds := selected["datasets"].([]View)[0]
		if ds["name"] != "current" || ds["description"] != "retained" || ds["missing"] != false || len(selected["missing_dataset_ids"].([]string)) != 0 {
			t.Fatal(selected)
		}
	}
	src.Node = "node"
	src.Variables = map[string][]CandidateVariable{"sys": make([]CandidateVariable, 201)}
	v := src.Response(labels, items[:1])
	if v["truncated"] != true || len(v["allowed_node_job_candidates"].(View)["previous_node_outputs"].([]View)) != 200 || len(v["allowed_soul_candidates"].(View)["dify_tools"].([]View)) != 1 {
		t.Fatal(v)
	}
}
