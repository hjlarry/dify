package usecase

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"reflect"
	"testing"
)

func TestGoldenQuestionRequests(t *testing.T) {
	for _, tt := range []struct {
		operation, model string
		raw, want        domain.Object
	}{
		{"createGoldenQuestion", "GoldenQuestionPayload", domain.Object{"question": " A ", "tags": []any{" test ", "", "test"}}, domain.Object{"question": "A", "tags": []any{"test"}, "metadata": domain.Object{"annotation": "", "evidenceText": "", "matchPolicy": "all"}, "expectedEvidenceIds": []any{}}},
		{"updateGoldenQuestion", "GoldenQuestionPayload", domain.Object{"question": " B "}, domain.Object{"question": "B", "metadata": domain.Object{"annotation": ""}, "tags": []any{}}},
		{"updateGoldenQuestion", "GoldenQuestionPayload", domain.Object{"question": " B ", "evidence_text": "", "expected_evidence_ids": []any{}}, domain.Object{"question": "B", "metadata": domain.Object{"annotation": "", "evidenceText": ""}, "tags": []any{}, "expectedEvidenceIds": []any{}}},
		{"matchGoldenQuestionEvidence", "GoldenQuestionEvidenceMatchPayload", domain.Object{"node_ids": []any{" a", "a", " "}, "top_k": 2}, domain.Object{"nodeIds": []any{"a"}, "minimumSimilarity": 0.7, "topK": 2}},
		{"createQualityBadCase", "BadCaseCreatePayload", domain.Object{"reason": " help ", "trace_id": "t", "tags": []any{" x", "x"}}, domain.Object{"reason": "help", "traceId": "t", "tags": []any{"x"}}},
		{"updateQualityBadCase", "BadCaseUpdatePayload", domain.Object{"reason": " help ", "status": "fixed", "expected_revision": 2, "tags": []any{" x", "x"}}, domain.Object{"reason": "help", "status": "fixed", "expectedRevision": 2, "tags": []any{" x", "x"}}},
	} {
		body, err := productPayload(tt.model, tt.raw)
		if err != nil {
			t.Fatal(tt.model, err)
		}
		if got := qualityRequest(tt.operation, body, tt.raw); !reflect.DeepEqual(got, tt.want) {
			t.Fatal(tt.model, got, tt.want)
		}
	}
}

// spec: knowledge-quality/a-stale-question-shows-its-reason
// spec: knowledge-quality/a-paused-question-shows-its-reason
// spec: knowledge-quality/a-question-without-a-recorded-status
func TestGoldenLifecycle(t *testing.T) {
	if got := goldenQuestionReply(domain.Object{"expectedEvidenceIds": []any{}}); got["status"] != "draft" || got["status_reason"] != nil {
		t.Fatal(got)
	}
	for _, tt := range []struct {
		meta   domain.Object
		status string
		reason any
	}{
		{nil, "active", nil},
		{domain.Object{"lifecycleStatus": "draft", "sourceAvailability": "disabled"}, "draft", nil},
		{domain.Object{"lifecycleStatus": "active", "sourceAvailability": "disabled"}, "paused", "source-disabled"},
		{domain.Object{"lifecycleStatus": "stale", "staleReason": "source-deleted"}, "stale", "source-deleted"},
		{domain.Object{"lifecycleStatus": "other", "matchPolicy": "other"}, "active", nil},
	} {
		got := goldenQuestionReply(domain.Object{"expectedEvidenceIds": []any{"n"}, "metadata": tt.meta})
		if got["status"] != tt.status || got["status_reason"] != tt.reason || got["match_policy"] != "all" {
			t.Fatal(got)
		}
	}
}
