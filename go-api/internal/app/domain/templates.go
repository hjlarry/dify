package domain

import (
	"context"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var ErrTemplateMissing = identity.Reject(404, "recommended_app_not_found", "Recommended app not found.")

type Templates interface {
	Page(ctx context.Context, language string, learn bool) (View, error)
	Detail(ctx context.Context, id string) (View, error)
}
