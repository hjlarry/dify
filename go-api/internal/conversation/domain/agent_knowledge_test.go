package domain

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestAgentKnowledgeRequestAdmission(t *testing.T) {
	fixture := func() AgentKnowledgeRequest {
		var base AgentKnowledgeRequest
		base.Caller.Tenant = uuid.NewString()
		base.Caller.App = uuid.NewString()
		base.Caller.User = uuid.NewString()
		base.Caller.Role = "account"
		base.Caller.Origin = "debugger"
		base.Query = "  topic  "
		base.Datasets = []string{uuid.NewString()}
		base.Retrieval.Mode = "multiple"
		k := 2
		base.Retrieval.TopK = &k
		return base
	}
	for _, patch := range []string{
		`{"dataset_ids":["invalid"]}`,
		`{"attachment_ids":["invalid"]}`,
		`{"retrieval":{"top_k":0}}`,
		`{"retrieval":{"mode":"other"}}`,
		`{"retrieval":{"mode":"single","model":{"name":"missing-provider"}}}`,
		`{"retrieval":{"reranking_model":{"provider":"demo"}}}`,
		`{"metadata_filtering":{"mode":"invalid"}}`,
		`{"metadata_filtering":{"mode":"manual","conditions":{"conditions":[{"name":"tier","comparison_operator":"invalid","value":"gold"}]}}}`,
	} {
		req := fixture()
		if err := json.Unmarshal([]byte(patch), &req); err != nil {
			t.Fatal(err)
		}
		if _, err := req.Search(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %s: %v", patch, err)
		}
	}
	base := fixture()
	if err := json.Unmarshal([]byte(`{"retrieval":{"reranking_model":{"provider":"demo","model":"rank"}},"metadata_filtering":{"mode":"manual","conditions":{"conditions":[{"name":"tier","comparison_operator":"is","value":"gold"}]}}}`), &base); err != nil {
		t.Fatal(err)
	}
	s, err := base.Search()
	if err != nil || s.Query != "topic" || s.TopK != 2 || s.Reranker == nil || s.Reranker.Model != "rank" || s.FilterMode != "manual" || len(s.Filter.Conditions) != 1 {
		t.Fatal(s, err)
	}
}
