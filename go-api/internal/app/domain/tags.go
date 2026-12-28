package domain

import (
	"context"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrTagMissing   = identity.Reject(404, "not_found", "Tag not found")
	ErrTagDuplicate = identity.Reject(400, "invalid_param", "Tag name already exists")
)

type Tag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Count string `json:"binding_count"`
}
type Binding struct {
	Kind   string   `json:"type"`
	Target string   `json:"target_id"`
	IDs    []string `json:"tag_ids"`
}

func TargetName(kind string) string {
	switch kind {
	case "app":
		return "App"
	case "knowledge":
		return "Dataset"
	case "skill":
		return "Skill"
	case "agent":
		return "Agent"
	}
	return ""
}

type Tags interface {
	TagPool(context.Context, Scope, string) (string, error)
	TagsFor(context.Context, Scope, string, string) ([]Tag, error)
	SaveTag(context.Context, Scope, Tag) (Tag, error)
	DeleteTag(context.Context, Scope, string, string) error
	BindTags(context.Context, Scope, Binding, bool) error
}
