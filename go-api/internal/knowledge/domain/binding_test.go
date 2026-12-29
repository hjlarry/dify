package domain_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestKnowledgeSpaceBindings(t *testing.T) {
	id := uuid.NewString()
	base := domain.Object{"id": "a", "name": "Guide", "control_space_id": id}
	for _, other := range []domain.Object{
		{"id": "B", "name": "guide", "control_space_id": uuid.NewString()},
		{"id": "GUIDE", "name": "Handbook", "control_space_id": uuid.NewString()},
		{"id": "B", "name": "A", "control_space_id": uuid.NewString()},
		{"id": "B", "name": "Handbook", "control_space_id": id},
		{"id": "B", "name": "Handbook", "control_space_id": uuid.NewString(), "is_missing": true},
	} {
		if _, err := domain.AgentSpaces([]domain.Object{base, other}, nil); err == nil {
			t.Fatal(other)
		}
	}
	if _, err := domain.AgentSpaces([]domain.Object{base}, []domain.Object{{"name": "GUIDE"}}); err == nil {
		t.Fatal("ambiguous legacy binding")
	}
}
