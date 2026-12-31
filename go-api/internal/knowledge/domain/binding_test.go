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

func TestAgentSpaceAliases(t *testing.T) {
	id := uuid.NewString()
	base := domain.Object{"id": " guide ", "name": " Handbook ", "description": "docs", "control_space_id": id}
	got, err := domain.AgentSpaces([]domain.Object{base}, nil)
	if err != nil || len(got) != 1 || got[0].ID != "guide" || got[0].Name != "Handbook" || got[0].Description == nil || *got[0].Description != "docs" || !got[0].Same(got[0]) {
		t.Fatal(got, err)
	}
	other := got[0]
	other.Description = nil
	if got[0].Same(other) || !other.Same(other) {
		t.Fatal("description change")
	}
	if _, err = domain.AgentSpaces(make([]domain.Object, 11), nil); err == nil {
		t.Fatal("too many bindings")
	}
	for field, bad := range (domain.Object{"id": " \t", "name": "line\nbreak", "control_space_id": "missing", "description": 42}) {
		old := base[field]
		base[field] = bad
		if _, err = domain.AgentSpaces([]domain.Object{base}, nil); err == nil {
			t.Error(field)
		}
		base[field] = old
	}
}
