package usecase

import (
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"reflect"
	"strings"
	"testing"
)

func TestQueryFilters(t *testing.T) {
	filters := domain.Object{
		"node_kinds": []any{"image", "table", "image"}, "createdBefore": " 2024-02-29T13:41:16+08:00 ", "languages": []any{" zh ", "en", "zh"},
		"custom_metadata": domain.Object{"conditions": []any{domain.Object{"name": "cost", "comparison_operator": "≥", "field_type": "number", "value": json.Number("3.5")}}},
	}
	body, err := productPayload("QueryCreatePayload", domain.Object{"query": "help", "filters": filters})
	expected := domain.Object{"nodeKinds": []any{"image", "table"}, "createdBefore": "2024-02-29T13:41:16+08:00", "languages": []any{"zh", "en"}, "customMetadata": domain.Object{"logicalOperator": "and", "conditions": []any{domain.Object{"name": "cost", "comparisonOperator": "≥", "fieldType": "number", "value": json.Number("3.5")}}}}
	if err != nil || !reflect.DeepEqual(body["filters"], expected) {
		t.Fatal(err, body)
	}
	condition := func(name, kind, op string, value any) domain.Object {
		return domain.Object{"customMetadata": domain.Object{"conditions": []any{domain.Object{"name": name, "comparisonOperator": op, "fieldType": kind, "value": value}}}}
	}
	for _, bad := range []domain.Object{
		{"created_after": "2025-02-29"}, {"createdBefore": "2025-W53-2"}, {"createdAfter": "2020-01-01T24:00"},
		{"source_ids": []any{" "}}, {"languages": []any{strings.Repeat(" ", 512) + "x"}}, {"nodeKinds": []any{" image "}},
		condition("system", "number", "=", 1), condition("id", "number", "=", "1"), condition("id", "number", "=", true), condition("id", "time", "is", "1999-02-29"),
		condition("id", "time", "before", int64(253402300800)), condition("id", "string", "after", "x"), condition("id", "time", "empty", strings.Repeat("x", 513)),
	} {
		if _, err := productPayload("AdmittedQueryRequest", domain.Object{"knowledgeSpaceId": "space", "query": "q", "filters": bad}); err == nil {
			t.Error(bad)
		}
	}
	for _, good := range []domain.Object{{"created_after": "20200229T121234Z"}, {"createdBefore": "2020-W53-7"}, condition("id", "time", "after", json.Number("1200.5")), condition("id", "time", "empty", nil)} {
		if _, err := productPayload("AdmittedQueryRequest", domain.Object{"knowledgeSpaceId": "space", "query": "q", "filters": good}); err != nil {
			t.Error(good, err)
		}
	}
}
