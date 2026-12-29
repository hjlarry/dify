package document

import (
	"context"
	"strings"
)

// Excerpt reads plain text for a model context. Unlike full-document
// extraction, this path never transfers the attachment to an external parser.
func Excerpt(ctx context.Context, ext string, data []byte, chars, pages int) (string, error) {
	if len(data) > maxInput {
		return "", ErrSize
	}
	if chars <= 0 {
		return "", nil
	}
	switch strings.ToLower(ext) {
	case ".pdf":
		if pages <= 0 {
			return "", nil
		}
		text, err := extractPDF(ctx, data, pages, chars)
		return strings.TrimSpace(text), err
	case ".docx", ".pptx", ".xlsx":
		return officeExcerpt(ctx, strings.ToLower(ext), data, chars)
	case ".rtf":
		return rtfText(ctx, data, chars)
	default:
		return "", Unsupported(ext)
	}
}
