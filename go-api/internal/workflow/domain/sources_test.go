package domain

import "testing"

func TestMergeMessageSources(t *testing.T) {
	type obj = map[string]any
	before := []obj{nil, {"dataset_id": "a", "document_id": "1", "position": 8}, {"knowledge_fs_citation": obj{"id": "receipt"}}}
	received := []obj{{"dataset_id": "a", "document_id": "1"}, {"dataset_id": "b", "document_id": "1"}, {"dataset_id": "b", "document_id": "1"}, {"knowledge_fs_citation": obj{"id": "receipt"}}, {"knowledge_fs_citation": obj{"id": "other"}}, {"knowledge_fs_citation": obj{"id": "other"}}}
	merged := MergeSources(before, received)
	if len(merged) != 5 || merged[2]["dataset_id"] != "b" || merged[4]["knowledge_fs_citation"].(obj)["id"] != "other" || before[1]["position"] != 8 {
		t.Fatal(merged)
	}
	for i, v := range merged {
		if v["position"] != i+1 {
			t.Fatal(merged)
		}
	}
	if len(MergeSources(merged, received)) != len(merged) {
		t.Fatal("repeated sources")
	}
}
