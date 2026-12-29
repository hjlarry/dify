package workflow

import (
	"errors"
	"testing"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestAgentCallMaterialPolicy(t *testing.T) {
	limits := knowledge.UploadLimits{File: 8, Image: 1, Blocked: []string{"exe"}}
	for _, tc := range []struct {
		name, media, ext string
		size             int64
		files            bool
		want             error
	}{
		{"pic.jpg", "image/jpeg; charset=utf-8", "jpg", 1 << 20, true, nil},
		{"pic.txt", "image/jpeg", "txt", 2 << 20, true, domain.ErrMaterialSize},
		{"pic.png", "text/plain", "txt", 2 << 20, true, domain.ErrMaterialSize},
		{"read.txt", "text/plain", "txt", 1, false, domain.ErrMaterialMedia},
		{"doc.exe", "text/plain", "txt", 1, true, domain.ErrMaterialType},
		{"doc.txt", "text/plain", "exe", 1, true, domain.ErrMaterialType},
		{"doc.txt", "text", "txt", 1, true, domain.ErrMaterialMetadata},
		{"../doc.txt", "text/plain", "txt", 1, true, domain.ErrMaterialMetadata},
	} {
		f := engine.File{Filename: tc.name, MIMEType: tc.media, Type: domain.MaterialKind(tc.media), Extension: tc.ext, Size: tc.size}
		if err := checkMaterial(f, tc.files, limits); !errors.Is(err, tc.want) {
			t.Error(tc, err)
		}
	}
}
