package usecase

import (
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/document"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

type AttachmentStore interface {
	Attachment(context.Context, domain.Scope, string) ([]byte, error)
}

func attachmentText(ctx context.Context, ext, media string, data []byte, chars int, vision bool) (string, error) {
	switch media {
	case "application/pdf":
		ext = ".pdf"
	case "application/rtf":
		ext = ".rtf"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		ext = ".docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		ext = ".xlsx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		ext = ".pptx"
	}
	switch strings.ToLower(ext) {
	case ".pdf", ".docx", ".pptx", ".xlsx", ".rtf":
		text, err := document.Excerpt(ctx, ext, data, chars, 100)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil && text != "" {
			return text, nil
		}
		if strings.EqualFold(ext, ".pdf") {
			return "[PDF has no extractable text; image-only content is not processed.]", nil
		}
		return "[Document has no extractable text.]", nil
	case ".csv", ".json", ".md", ".markdown", ".py", ".js", ".jsx", ".ts", ".tsx", ".txt", ".yaml", ".yml":
	default:
		if !strings.HasPrefix(media, "text/") {
			if vision && strings.HasPrefix(media, "image/") {
				return "[Image attachment is provided separately as multimodal content.]", nil
			}
			return "[Binary attachment available as uploaded file metadata only.]", nil
		}
	}
	text := strings.ToValidUTF8(string(data), "�")
	if utf8.RuneCountInString(text) > chars {
		for i := range text {
			if chars == 0 {
				return text[:i] + "\n[TRUNCATED]", nil
			}
			chars--
		}
	}
	return text, nil
}

// The text budget counts Unicode characters and includes each file's label.
// A vision model still receives images after the text budget has been spent.
func attachments(ctx context.Context, store AttachmentStore, sc domain.Scope, in []domain.Attachment, vision bool) (string, []provider.Object, error) {
	var sections []string
	var images []provider.Object
	left := 20000
	for _, a := range in {
		media := domain.GuessMime(a.Name)
		if a.Mime != nil {
			media = *a.Mime
		}
		var size int64
		if a.Size != nil {
			size = *a.Size
		}
		header := fmt.Sprintf("--- %s (%s, %d bytes) ---\n", a.Name, media, size)
		length := utf8.RuneCountInString(header)
		if left <= length {
			left = 0
		}
		image := vision && strings.HasPrefix(media, "image/")
		if left == 0 && !image {
			continue
		}
		data, err := store.Attachment(ctx, sc, a.Tool)
		if err != nil {
			return "", nil, err
		}
		ext := path.Ext(a.Name)
		if image {
			format := strings.TrimPrefix(ext, ".")
			if format == "" {
				format = strings.TrimPrefix(media, "image/")
			}
			images = append(images, provider.Object{"type": "image", "format": format, "mime_type": media, "filename": a.Name, "base64_data": base64.StdEncoding.EncodeToString(data), "url": "", "detail": "low"})
		}
		if left > 0 {
			body, err := attachmentText(ctx, ext, media, data, left-length, vision)
			if err != nil {
				return "", nil, err
			}
			sections = append(sections, header+body)
			left -= length + utf8.RuneCountInString(body)
		}
	}
	return strings.Join(sections, "\n\n"), images, nil
}
