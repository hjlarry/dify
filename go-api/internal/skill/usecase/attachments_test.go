package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type assets map[string]string

func (a assets) Attachment(ctx context.Context, sc domain.Scope, id string) ([]byte, error) {
	s, ok := a[id]
	if !ok {
		return nil, domain.ErrMissing
	}
	return []byte(s), nil
}

func TestSkillAttachments(t *testing.T) {
	store := assets{"note": "文字", "image": "PNG!", "large": strings.Repeat("好", 21000), "doc": `{\rtf1 Notes\par Line 2}`}
	ctx, sc := t.Context(), domain.Scope{}
	data := []domain.Attachment{{Name: "notes.rtf", Tool: "doc"}, {Name: "a.txt", Tool: "note"}, {Name: "img.png", Tool: "image"}}
	text, images, err := attachments(ctx, store, sc, data, false)
	if err != nil || len(images) != 0 || !strings.Contains(text, "Notes\nLine 2") || !strings.Contains(text, "文字") || !strings.Contains(text, "[Binary attachment") {
		t.Fatal(text, images, err)
	}
	text, images, err = attachments(ctx, store, sc, data, true)
	if err != nil || len(images) != 1 || images[0]["base64_data"] != "UE5HIQ==" || images[0]["filename"] != "img.png" || !strings.Contains(text, "multimodal content") {
		t.Fatal(text, images, err)
	}
	data = append([]domain.Attachment{{Name: "test.md", Tool: "large"}}, data...)
	text, images, err = attachments(ctx, store, sc, data, true)
	if err != nil || len(images) != 1 || !strings.HasSuffix(text, "[TRUNCATED]") || strings.Count(text, "好") < 19900 || strings.Contains(text, "notes.rtf") {
		t.Fatal(len(text), images, err)
	}
	if _, _, err = attachments(ctx, store, sc, []domain.Attachment{{Name: "foreign.txt", Tool: "other"}}, false); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
